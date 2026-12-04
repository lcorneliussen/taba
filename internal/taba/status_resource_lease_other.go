//go:build !darwin && !linux

package taba

import "os"

func statusResourceLeaseEvents(*os.File) (<-chan struct{}, func()) {
	return nil, func() {}
}
