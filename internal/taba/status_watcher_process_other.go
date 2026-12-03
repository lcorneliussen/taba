//go:build !darwin && !linux

package taba

func readStatusWatcherProcess(pid int) (statusWatcherProcess, bool) {
	return statusWatcherProcess{}, false
}
