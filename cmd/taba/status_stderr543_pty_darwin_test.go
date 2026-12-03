//go:build darwin

package main

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// status543PTYName unlocks a pseudo-terminal master and names its slave, as
// grantpt, unlockpt and ptsname do on darwin.
func status543PTYName(master int) (string, error) {
	if err := unix.IoctlSetInt(master, unix.TIOCPTYGRANT, 0); err != nil {
		return "", err
	}
	if err := unix.IoctlSetInt(master, unix.TIOCPTYUNLK, 0); err != nil {
		return "", err
	}
	var st unix.Stat_t
	if err := unix.Fstat(master, &st); err != nil {
		return "", err
	}
	return fmt.Sprintf("/dev/ttys%03d", unix.Minor(uint64(st.Rdev))), nil
}

const (
	status543GetTermios = unix.TIOCGETA
	status543SetTermios = unix.TIOCSETA
)
