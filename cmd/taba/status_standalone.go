package main

import (
	"context"
	"encoding/json"
	"io"
	"time"

	"taba.sh/taba/internal/wtc"
)

type statusStandaloneFormat int

const (
	statusStandaloneMarkdown statusStandaloneFormat = iota
	statusStandaloneText
	statusStandaloneJSON
)

// statusStandaloneTimeout bounds the Git and forge reads of one checkout.
const statusStandaloneTimeout = 60 * time.Second

// runStatusStandalone writes the status of the ordinary Git checkout holding
// cwd. handled is false when cwd is not inside a Git work tree, leaving the
// caller's discovery error in place.
func runStatusStandalone(w io.Writer, cwd string, withForge bool, format statusStandaloneFormat) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), statusStandaloneTimeout)
	defer cancel()
	status, ok, err := wtc.StatusStandaloneContext(ctx, cwd, withForge)
	if err != nil {
		return true, err
	}
	if !ok {
		return false, nil
	}
	switch format {
	case statusStandaloneJSON:
		err = json.NewEncoder(w).Encode(status)
	case statusStandaloneText:
		_, err = io.WriteString(w, status.Text())
	default:
		_, err = io.WriteString(w, status.Markdown())
	}
	return true, err
}
