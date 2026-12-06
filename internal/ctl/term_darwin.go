//go:build darwin
// +build darwin

package ctl

import "golang.org/x/sys/unix"

func disableEcho(fd int) (func() error, error) {
	old, err := unix.IoctlGetTermios(fd, unix.TIOCGETA)
	if err != nil {
		return nil, err
	}
	state := *old
	state.Lflag &^= unix.ECHO
	if err := unix.IoctlSetTermios(fd, unix.TIOCSETA, &state); err != nil {
		return nil, err
	}
	return func() error {
		return unix.IoctlSetTermios(fd, unix.TIOCSETA, old)
	}, nil
}
