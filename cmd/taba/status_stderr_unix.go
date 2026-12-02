//go:build unix

package main

import (
	"os"
	"runtime/debug"

	"golang.org/x/sys/unix"
)

// statusStderrRedirect makes descriptor 2 the write end of a new pipe and
// returns its read end, with the function that puts the original descriptor
// back. Descriptor 2 stays inheritable, so children and their descendants
// write into the pipe too, including before exec. The saved original is
// close-on-exec and receives Go's fatal crash output meanwhile.
func statusStderrRedirect() (*os.File, func(), error) {
	saved, err := unix.Dup(2)
	if err != nil {
		return nil, nil, err
	}
	unix.CloseOnExec(saved)
	reader, writer, err := os.Pipe()
	if err != nil {
		unix.Close(saved)
		return nil, nil, err
	}
	// Fd leaves the shared write end blocking, as stderr is expected to be.
	if err := unix.Dup2(int(writer.Fd()), 2); err != nil {
		writer.Close()
		reader.Close()
		unix.Close(saved)
		return nil, nil, err
	}
	writer.Close()
	terminal := os.NewFile(uintptr(saved), "stderr")
	_ = debug.SetCrashOutput(terminal, debug.CrashOptions{})
	return reader, func() {
		_ = unix.Dup2(saved, 2)
		_ = debug.SetCrashOutput(nil, debug.CrashOptions{})
		terminal.Close()
	}, nil
}
