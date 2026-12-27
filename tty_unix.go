//go:build !windows

package main

import "golang.org/x/sys/unix"

func hideTyping(fd int) error {
	t, err := unix.IoctlGetTermios(fd, ioctlGet)
	if err != nil {
		return err
	}
	t.Lflag &^= unix.ECHO
	return unix.IoctlSetTermios(fd, ioctlSet, t)
}
