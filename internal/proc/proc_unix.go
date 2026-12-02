//go:build linux || darwin

package proc

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"sync/atomic"
	"syscall"

	"golang.org/x/sys/unix"
)

// forwarded are the signals passed on to the child. Broker catches them
// so it stays alive until the child exits. SIGTSTP and SIGCONT keep their
// defaults, so job control stops and resumes broker along with the child.
var forwarded = []os.Signal{
	unix.SIGINT, unix.SIGQUIT, unix.SIGTERM, unix.SIGHUP, unix.SIGUSR1, unix.SIGUSR2,
}

// Run starts cmd, forwards signals to it until it exits, and returns its
// exit status: its exit code, or 128+N when signal N killed it. Failures
// to start are *StartError. Once cmd has started, the only error is a
// failure copying its output.
//
// Output goes on being copied after cmd exits, until whatever it left
// running closes it too. A signal that would end cmd ends that wait: there
// is nothing left to pass it on to, and broker must not outlive it.
func Run(cmd *exec.Cmd) (int, error) {
	sigs := make(chan os.Signal, 16)
	for _, s := range forwarded {
		// A signal broker was started ignoring (nohup, a background job
		// of a non-interactive shell) stays ignored, as it does for the
		// child.
		if !signal.Ignored(s) {
			signal.Notify(sigs, s)
		}
	}
	defer signal.Stop(sigs)

	out, err := capture(cmd)
	if err != nil {
		return 0, err
	}
	if err := cmd.Start(); err != nil {
		out.abandon()
		return 0, &StartError{Err: err}
	}
	copied := out.start()
	done := make(chan struct{})
	// orphaned gets a signal that found cmd gone.
	orphaned := make(chan unix.Signal, 1)
	var exited atomic.Bool
	go func() {
		for {
			select {
			case s := <-sigs:
				// The terminal already sent its keyboard signals to the
				// whole foreground process group, child included; sending
				// SIGINT twice makes some tools force quit.
				if (s == unix.SIGINT || s == unix.SIGQUIT) && !exited.Load() && foreground() {
					continue
				}
				if err := cmd.Process.Signal(s); errors.Is(err, os.ErrProcessDone) && ends(s) {
					select {
					case orphaned <- s.(unix.Signal):
					default:
					}
				}
			case <-done:
				return
			}
		}
	}()
	err = cmd.Wait()
	exited.Store(true)
	select {
	case cerr := <-copied:
		if err == nil {
			err = cerr
		}
	case s := <-orphaned:
		out.abandon()
		<-copied
		close(done)
		return 128 + int(s), nil
	}
	close(done)

	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return 0, err
	}
	ws := cmd.ProcessState.Sys().(syscall.WaitStatus)
	if ws.Signaled() {
		return 128 + int(ws.Signal()), nil
	}
	return ws.ExitStatus(), nil
}

// ends reports whether s ends a process that does not catch it and is the
// kind of signal sent for that.
func ends(s os.Signal) bool {
	return s == unix.SIGTERM || s == unix.SIGINT || s == unix.SIGHUP || s == unix.SIGQUIT
}

// output is the child's stdout and stderr on their way through broker.
type output struct {
	streams []stream
}

type stream struct {
	r, w *os.File
	dst  io.Writer
}

// capture puts a pipe in place of each of cmd's outputs that is not a file
// of its own, as cmd.Start would, but one whose reading can be stopped.
func capture(cmd *exec.Cmd) (*output, error) {
	out := &output{}
	pipe := func(dst io.Writer) (io.Writer, error) {
		if _, ok := dst.(*os.File); ok || dst == nil {
			return dst, nil
		}
		r, w, err := os.Pipe()
		if err != nil {
			return nil, err
		}
		out.streams = append(out.streams, stream{r: r, w: w, dst: dst})
		return w, nil
	}
	var err error
	same := sameWriter(cmd.Stdout, cmd.Stderr)
	if cmd.Stdout, err = pipe(cmd.Stdout); err == nil && same {
		cmd.Stderr = cmd.Stdout
	} else if err == nil {
		cmd.Stderr, err = pipe(cmd.Stderr)
	}
	if err != nil {
		out.abandon()
		return nil, err
	}
	return out, nil
}

// sameWriter reports whether a and b are one writer, which cmd must then
// not write to from two places at once.
func sameWriter(a, b io.Writer) bool {
	defer func() { _ = recover() }() // a type == cannot compare
	return a != nil && a == b
}

// start copies the outputs of a started child, and delivers the first
// error once all of them have ended.
func (o *output) start() <-chan error {
	errs := make(chan error, len(o.streams))
	for _, s := range o.streams {
		s.w.Close() // the child has its own
		go func() {
			_, err := io.Copy(s.dst, s.r)
			s.r.Close() // a child still writing hears of it
			if errors.Is(err, os.ErrClosed) {
				err = nil // abandoned
			}
			errs <- err
		}()
	}
	done := make(chan error, 1)
	go func() {
		var first error
		for range o.streams {
			if err := <-errs; first == nil {
				first = err
			}
		}
		done <- first
	}()
	return done
}

// abandon stops copying and drops the pipes.
func (o *output) abandon() {
	for _, s := range o.streams {
		s.r.Close()
		s.w.Close()
	}
}

// foreground reports whether broker's process group is the foreground
// group of its controlling terminal, so keyboard signals reach the child
// directly.
func foreground() bool {
	fd, err := unix.Open("/dev/tty", unix.O_RDONLY|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return false
	}
	defer unix.Close(fd)
	pgrp, err := unix.IoctlGetInt(fd, unix.TIOCGPGRP)
	return err == nil && pgrp == unix.Getpgrp()
}
