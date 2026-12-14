package main

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var describedTag = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)(-[0-9A-Za-z.-]+)?-\d+-g[0-9a-f]+$`)

func sourceVersion(ctx context.Context, source string) (string, error) {
	git := func(args ...string) (string, error) {
		out, err := exec.CommandContext(ctx, "git", append([]string{"-C", source}, args...)...).CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("git %s in %s: %v: %s", strings.Join(args, " "), source, err, strings.TrimSpace(string(out)))
		}
		return strings.TrimSpace(string(out)), nil
	}
	describe, err := git("describe", "--tags", "--long", "--match", "v[0-9]*")
	if err != nil {
		return "", fmt.Errorf("%w; fetch the release tags (a full clone) or pass -version", err)
	}
	m := describedTag.FindStringSubmatch(describe)
	if m == nil {
		return "", fmt.Errorf("cannot derive a version from %q; pass -version", describe)
	}
	patch, _ := strconv.Atoi(m[3])
	if m[4] == "" {
		patch++
	}
	sha, err := git("rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	stamp, err := git("log", "-1", "--format=%ct")
	if err != nil {
		return "", err
	}
	seconds, err := strconv.ParseInt(stamp, 10, 64)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s.%s.%d-edge.%s.g%s", m[1], m[2], patch, time.Unix(seconds, 0).UTC().Format("20060102150405"), sha[:12]), nil
}

func buildSource(ctx context.Context, source, version, output string) error {
	out, err := filepath.Abs(output)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "go", "build", "-trimpath", "-ldflags", "-s -w -X main.version="+version, "-o", out, "./cmd/taba")
	cmd.Dir = source
	if log, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("go build in %s: %v: %s", source, err, strings.TrimSpace(string(log)))
	}
	return nil
}
