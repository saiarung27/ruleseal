//go:build !windows

package main

import (
	"errors"
	"os"
	"os/exec"

	"golang.org/x/sys/unix"
)

// tryLock reports whether somebody else has the lock. The system frees it when
// the program ends, however it ends.
func tryLock(f *os.File) (busy bool, err error) {
	err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	return errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EINTR), err
}

// inUse is about Windows; elsewhere an open file can be read, moved and deleted.
func inUse(error) bool { return false }

func noWindow(*exec.Cmd) {}
