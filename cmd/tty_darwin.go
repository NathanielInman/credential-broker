package cmd

import "golang.org/x/sys/unix"

// maxTyped is the most a terminal takes on one line (MAX_CANON, less the
// newline). It drops what is past that without a word.
const maxTyped = 1023

// fread is FREAD from sys/fcntl.h: flush the input queue.
const fread = 0x1

func flushInput(fd int) { _ = unix.IoctlSetPointerInt(fd, unix.TIOCFLUSH, fread) }
