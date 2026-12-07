package main

import (
	"encoding/json"
	"os"
	"sync"

	"taba.sh/taba/internal/taba"
)

const statusProgressFileEnv = "TABA_STATUS_PROGRESS_FILE"

func logStatusProgressToFile(c *taba.Context, path string) (stop func()) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return func() {}
	}
	var mu sync.Mutex
	c.StatusProgress = func(message string) {
		line, err := json.Marshal(struct {
			Message string `json:"message"`
		}{message})
		if err != nil {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		_, _ = f.Write(append(line, '\n'))
	}
	return func() {
		mu.Lock()
		defer mu.Unlock()
		_ = f.Close()
	}
}
