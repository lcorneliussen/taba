//go:build linux

package main

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// status543PTYName unlocks a pseudo-terminal master and names its slave, as
// unlockpt and ptsname do on linux.
func status543PTYName(master int) (string, error) {
	if err := unix.IoctlSetPointerInt(master, unix.TIOCSPTLCK, 0); err != nil {
		return "", err
	}
	n, err := unix.IoctlGetInt(master, unix.TIOCGPTN)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("/dev/pts/%d", n), nil
}

const (
	status543GetTermios = unix.TCGETS
	status543SetTermios = unix.TCSETS
)
