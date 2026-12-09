package taba

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var globalInstall = regexp.MustCompile(`mise use (?:-g|--global) (` + regexp.QuoteMeta(cliMiseTool) + `|` + regexp.QuoteMeta(legacyCLIMiseTool) + `)@([^\s` + "`" + `'"]+)`)

func exactGlobalInstalls(text string) []string {
	var found []string
	for _, m := range globalInstall.FindAllStringSubmatch(text, -1) {
		if m[1] != cliMiseTool || m[2] != "latest" {
			found = append(found, m[0])
		}
	}
	return found
}

func TestExactGlobalInstalls697(t *testing.T) {
	for text, want := range map[string]int{
		"mise use -g " + cliMiseTool + "@latest":                 0,
		"mise use --global " + cliMiseTool + "@latest\n":         0,
		"mise use -g " + cliMiseTool + "@0.2.0":                  1,
		"mise use -g " + cliMiseTool + "@<version>":              1,
		"`mise use -g " + cliMiseTool + "@${version}`":           1,
		"mise use -g " + legacyCLIMiseTool + "@latest":           1,
		"mise use " + cliMiseTool + "@0.2.0 in a project":        0,
		"mise use -g github:other/tool@1.0.0 and something else": 0,
	} {
		if got := len(exactGlobalInstalls(text)); got != want {
			t.Errorf("%q: %d exact global installs, want %d", text, got, want)
		}
	}
}

func TestInstallDocsUseLatestGlobally697(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	skip := map[string]bool{"internal/taba/release-notes": true, "tools/lint/testdata": true, "node_modules": true, ".git": true}
	var bad []string
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if skip[rel] || skip[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		switch filepath.Ext(path) {
		case ".md", ".sh", ".txt", ".toml", ".yml", ".yaml", ".mjs", ".js", ".ts":
		case ".go":
			if strings.HasSuffix(path, "_test.go") {
				return nil
			}
		default:
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range exactGlobalInstalls(string(data)) {
			bad = append(bad, rel+": "+m)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(bad) > 0 {
		t.Fatalf("install instructions must use `mise use -g %s@latest`; exact versions belong in project pins:\n%s", cliMiseTool, strings.Join(bad, "\n"))
	}
}
