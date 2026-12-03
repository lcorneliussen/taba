//go:build !unix

package main

import "os"

// statusStderrRedirect does not redirect descriptor 2 here; the live view
// runs as before.
func statusStderrRedirect() (*os.File, func(), error) { return nil, nil, nil }
