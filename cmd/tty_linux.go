package cmd

import "golang.org/x/sys/unix"

// maxTyped is the most a terminal takes on one line (N_TTY's 4096 byte
// buffer, less the newline). It drops what is past that without a word.
const maxTyped = 4095

func flushInput(fd int) { _ = unix.IoctlSetInt(fd, unix.TCFLSH, unix.TCIFLUSH) }
