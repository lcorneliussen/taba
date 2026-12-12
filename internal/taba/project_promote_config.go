package taba

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// backupFile reports whether name is a backup or editor file: a copy someone
// kept by hand or an editor's swap file, never configuration.
func backupFile(name string) bool {
	switch {
	case strings.HasPrefix(name, ".#"), strings.HasPrefix(name, "#") && strings.HasSuffix(name, "#"), strings.HasSuffix(name, "~"):
		return true
	}
	return slices.Contains([]string{".bak", ".orig", ".rej", ".swp", ".swo"}, filepath.Ext(name))
}

// backupFiles lists the backup and editor files under dir, relative to it.
func backupFiles(dir string) ([]string, error) {
	var found []string
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && path == dir {
			return nil
		}
		if err != nil || entry.IsDir() || !backupFile(entry.Name()) {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		found = append(found, rel)
		return err
	})
	return found, err
}

// onlyBackups reports whether dir holds nothing but backup and editor files,
// Finder's .DS_Store and the folders around them.
func onlyBackups(dir string) bool {
	only := true
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() && !backupFile(entry.Name()) && entry.Name() != ".DS_Store" {
			only = false
			return filepath.SkipAll
		}
		return nil
	})
	return err == nil && only
}

// leaveBackupsBehind moves the backup and editor files that came along with
// the collection's configuration back to where they were, so that the
// project's configuration holds none of them.
func leaveBackupsBehind(config, from string) error {
	found, err := backupFiles(config)
	if err != nil {
		return err
	}
	for _, rel := range found {
		target := filepath.Join(from, rel)
		if _, err := os.Lstat(target); err == nil {
			return fmt.Errorf("%s already exists, so %s stays in the project's configuration; nothing was overwritten. Move one of them aside and rerun to complete the promotion", target, filepath.Join(config, rel))
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := os.Rename(filepath.Join(config, rel), target); err != nil {
			return err
		}
	}
	return nil
}

// legacySettingsFile is the settings file name before taba.toml.
const legacySettingsFile = "wtc.toml" // taba:allow-wtc: promotion renames the legacy settings file

// adoptTabaConfigName renames a project configuration's legacy settings file
// to taba.toml, unless both are there.
func adoptTabaConfigName(config string) error {
	legacy, current := filepath.Join(config, legacySettingsFile), filepath.Join(config, "taba.toml")
	if _, err := os.Lstat(current); err == nil || !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if _, err := os.Lstat(legacy); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	return os.Rename(legacy, current)
}

// promoteConfigSteps plans what promotion does with the collection's
// configuration beyond moving it: the settings file takes the taba name, and
// backup and editor files stay with the collection.
func promoteConfigSteps(p *PromotePlan, config string) []InitStep {
	exists := func(path string) bool { _, err := os.Lstat(path); return err == nil }
	stays := filepath.Join(p.Collection, p.Config)
	current := ""
	for _, dir := range []string{config, stays, filepath.Join(p.Source, p.Config)} {
		if exists(dir) && !onlyBackups(dir) {
			current = dir
			break
		}
	}
	var steps []InitStep
	if current != "" && exists(filepath.Join(current, legacySettingsFile)) && !exists(filepath.Join(current, "taba.toml")) {
		steps = append(steps, InitStep{Action: "rename", Path: filepath.Join(config, "taba.toml"), Detail: "the collection's " + legacySettingsFile + " becomes the project's taba.toml; the settings stay as they are"})
	}
	var left []string
	for _, dir := range []string{current, stays} {
		if dir == "" {
			continue
		}
		found, _ := backupFiles(dir)
		for _, rel := range found {
			if !slices.Contains(left, rel) {
				left = append(left, rel)
			}
		}
	}
	slices.Sort(left)
	for _, rel := range left {
		steps = append(steps, InitStep{Action: "keep", Path: filepath.Join(stays, rel), Detail: "a backup or editor file: it stays with the collection and does not become project configuration"})
	}
	return steps
}
