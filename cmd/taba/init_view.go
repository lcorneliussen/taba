package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/term"
	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/taba"
)

const (
	initToneHeading = "1"
	initToneLabel   = "1"
	initToneDim     = "2"
	initToneAction  = "36"
	initToneWrite   = "32"
	initToneWarning = "33"
	initToneBlocker = "1;31"
	initLabelWidth  = 10
)

type initView struct {
	verbose bool
	color   bool
	width   int
}

var initTerminal = func(f *os.File) (terminal bool, width int) {
	if !term.IsTerminal(f.Fd()) {
		return false, 0
	}
	width, _, _ = term.GetSize(f.Fd())
	return true, width
}

func initViewFor(f *os.File, verbose bool) initView {
	terminal, width := initTerminal(f)
	v := initView{verbose: verbose, width: width}
	if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv("COLUMNS"))); err == nil && n > 0 && !terminal {
		v.width = n
	}
	v.color = terminal && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"
	return v
}

func (v initView) paint(tone, value string) string {
	if !v.color || value == "" {
		return value
	}
	return "\x1b[" + tone + "m" + value + "\x1b[0m"
}

func (v initView) wrap(text string, indent int) []string {
	if v.width <= indent+20 {
		return []string{text}
	}
	return wrapLines(text, v.width-indent, v.width-indent)
}

func (v initView) row(b *strings.Builder, label, text string, warnings []string) {
	pad := strings.Repeat(" ", 2+initLabelWidth)
	first := true
	line := func(s, tone string) {
		if first {
			fmt.Fprintf(b, "  %s%s%s\n", v.paint(initToneLabel, label), strings.Repeat(" ", initLabelWidth-len(label)), v.paint(tone, s))
			first = false
			return
		}
		fmt.Fprintf(b, "%s%s\n", pad, v.paint(tone, s))
	}
	if text != "" {
		for _, l := range v.wrap(text, 2+initLabelWidth) {
			line(l, "")
		}
	}
	for _, w := range warnings {
		for _, l := range v.wrap(w, 2+initLabelWidth) {
			line(l, initToneWarning)
		}
	}
}

func (v initView) hanging(b *strings.Builder, label, text, tone string) {
	lines := v.wrap(text, len(label)+1)
	fmt.Fprintf(b, "%s %s\n", v.paint(tone, label), lines[0])
	for _, l := range lines[1:] {
		fmt.Fprintf(b, "%s%s\n", strings.Repeat(" ", len(label)+1), l)
	}
}

func actionTone(action string) string {
	switch action {
	case "clone", "merge", "move", "relink", "join", "register":
		return initToneAction
	case "write", "update":
		return initToneWrite
	case "remove", "note":
		return initToneWarning
	case "later", "keep", "check", "run":
		return initToneDim
	}
	return ""
}

func promoteSummaryShown(plan taba.InitPlan, v initView) bool {
	return !v.verbose && plan.Choice == taba.InitPromote && !plan.Resumed && plan.Promote != nil && plan.Promote.Summary != nil
}

func names(list []string) string {
	switch len(list) {
	case 0:
		return ""
	case 1:
		return list[0]
	}
	return strings.Join(list[:len(list)-1], ", ") + " and " + list[len(list)-1]
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

func homePath(path string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if rel, err := filepath.Rel(home, path); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			return filepath.Join("~", rel)
		}
	}
	return path
}

func commonDir(paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	dir := filepath.Dir(paths[0])
	for _, p := range paths[1:] {
		for dir != filepath.Dir(dir) && !strings.HasPrefix(filepath.Dir(p)+string(filepath.Separator), dir+string(filepath.Separator)) {
			dir = filepath.Dir(dir)
		}
	}
	if dir == filepath.Dir(dir) {
		return ""
	}
	return dir
}

func writePromoteSummary(b *strings.Builder, plan taba.InitPlan, v initView) {
	p, s := plan.Promote, plan.Promote.Summary
	show := func(path string) string { return homePath(displayPath(plan.Directory, path)) }
	n := len(s.Members)
	var heading string
	switch {
	case p.Layout == taba.PromoteMoveDown:
		heading = fmt.Sprintf("Promote the ad-hoc collection into a project at %s; it moves down into %s/", p.Root, p.Name)
	case n == 1:
		heading = fmt.Sprintf("Promote the ad-hoc collection %s into a project at %s", p.Name, p.Root)
	default:
		heading = fmt.Sprintf("Promote %d ad-hoc collections into a project at %s", n, p.Root)
	}
	for _, line := range v.wrap(heading, 0) {
		fmt.Fprintf(b, "%s\n", v.paint(initToneHeading, line))
	}

	settings := fmt.Sprintf("%s's registry, settings and hooks become the project's", s.Settings)
	if s.SettingsWhy != "" {
		settings = fmt.Sprintf("from %s (%s)", s.Settings, s.SettingsWhy)
	}
	var merged []string
	for _, m := range s.Members {
		for _, setting := range m.Settings {
			merged = append(merged, setting.Key+" from "+m.Name)
		}
	}
	if len(merged) > 4 {
		merged = append(merged[:4], fmt.Sprintf("%d more", len(merged)-4))
	}
	if len(merged) > 0 {
		settings += "; merged in: " + strings.Join(merged, ", ")
	}
	v.row(b, "settings", settings, nil)

	everyone := fmt.Sprintf("for all %d", n)
	switch n {
	case 1:
		everyone = "for it"
	case 2:
		everyone = "for both"
	}
	secrets := fmt.Sprintf("%s %s, holding %s", show(s.Secrets), everyone, plural(s.SecretsFiles, "secret", "secrets"))
	if s.SecretsFiles == 0 {
		secrets = fmt.Sprintf("%s %s, no secrets yet", show(s.Secrets), everyone)
	}
	var moving []string
	for _, m := range s.Members {
		switch m.SecretsChange {
		case taba.SecretsMove:
			moving = append(moving, fmt.Sprintf("%s's own %s moves there", m.Name, strings.TrimPrefix(show(m.Secrets), m.Name+string(filepath.Separator))))
		case taba.SecretsMerge:
			moving = append(moving, fmt.Sprintf("%s's own %s merges in", m.Name, strings.TrimPrefix(show(m.Secrets), m.Name+string(filepath.Separator))))
		case taba.SecretsCopied:
			moving = append(moving, fmt.Sprintf("%s's %s is copied in", m.Name, show(m.Secrets)))
		}
	}
	if len(moving) > 0 {
		secrets += "; " + strings.Join(moving, "; ")
	}
	var gaining, github, leftover []string
	for _, m := range s.Members {
		if m.Gains > 0 {
			gaining = append(gaining, m.Name)
		}
		if m.GitHub {
			github = append(github, m.Name)
		}
		if m.Leftover != "" {
			leftover = append(leftover, show(m.Leftover))
		}
	}
	var warnings []string
	switch len(gaining) {
	case 0:
	case 1:
		warnings = append(warnings, gaining[0]+" gets secrets from it that it lacks now")
	case n:
		warnings = append(warnings, fmt.Sprintf("all %d get secrets from it that they lack now", n))
	default:
		warnings = append(warnings, names(gaining)+" get secrets from it that they lack now")
	}
	switch len(github) {
	case 0:
	case 1:
		warnings = append(warnings, "GH_CONFIG_DIR is then set for "+github[0])
	case n:
		warnings = append(warnings, "GH_CONFIG_DIR is then set for all of them")
	default:
		warnings = append(warnings, "GH_CONFIG_DIR is then set for "+names(github))
	}
	switch len(leftover) {
	case 0:
	case 1:
		warnings = append(warnings, leftover[0]+" is left over and no longer used")
	default:
		warnings = append(warnings, names(leftover)+" are left over and no longer used")
	}
	v.row(b, "secrets", secrets, warnings)

	var copied []string
	here, later, more := 0, 0, 0
	for _, o := range s.Owners {
		switch {
		case o.Copied != "":
			copied = append(copied, o.Copied)
		case o.Here:
			here++
		default:
			later++
		}
		more += len(o.Merged)
	}
	var parts []string
	if len(copied) > 0 {
		part := fmt.Sprintf("%d copied", len(copied))
		if dir := commonDir(copied); dir != "" {
			part += " from " + show(dir)
		}
		parts = append(parts, part)
	}
	if here > 0 {
		parts = append(parts, fmt.Sprintf("%d already here", here))
	}
	if later > 0 {
		parts = append(parts, fmt.Sprintf("%d cloned when first used", later))
	}
	owners := plural(len(s.Owners), "repository", "repositories") + " into " + show(filepath.Join(p.Root, ".bare")) + "/"
	if len(parts) > 0 {
		owners += " (" + strings.Join(parts, ", ") + ")"
	}
	if more > 0 {
		owners += fmt.Sprintf("; the branches of %s merged in, each once", plural(more, "other copy", "other copies"))
	}
	v.row(b, "owners", owners, nil)

	memberNames := make([]string, 0, n)
	relinked := 0
	var dirty []string
	for _, m := range s.Members {
		memberNames = append(memberNames, m.Name)
		relinked += m.Relinked
		for _, c := range m.Uncommitted {
			dirty = append(dirty, fmt.Sprintf("%s (%s)", show(c.Worktree), plural(c.Paths, "path", "paths")))
		}
	}
	var members string
	switch {
	case p.Layout == taba.PromoteMoveDown:
		members = fmt.Sprintf("%s moves down into %s/, by renaming", filepath.Base(p.Source), p.Name)
	case n == 1:
		members = memberNames[0] + " stays in place"
	default:
		members = names(memberNames) + ", each staying in place"
	}
	members += "; " + plural(relinked, "worktree", "worktrees") + " re-pointed"
	warnings = nil
	if len(dirty) == 0 {
		members += ", none with uncommitted work"
	} else {
		warnings = append(warnings, fmt.Sprintf("%d with uncommitted work, which stays as it is: %s", len(dirty), strings.Join(dirty, ", ")))
	}
	v.row(b, "members", members, warnings)

	if len(p.Kept) > 0 {
		kept := strings.Join(p.Kept, ", ")
		switch pin := plan.RootPin; {
		case pin.Outdated() != "":
			kept += fmt.Sprintf(", where %s moves from %s %s to %s", pin.File, branding.Name(), pin.Version, pin.Update)
		case pin != nil:
			kept += fmt.Sprintf(", where %s selects %s %s", pin.File, branding.Name(), pin.Version)
		case p.KeptVersion != "":
			kept += fmt.Sprintf(", which selects %s %s", branding.Name(), p.KeptVersion)
		}
		v.row(b, "kept", kept, nil)
	}
	v.hanging(b, "Guarantees:", "nothing is re-cloned or reset; branches only move forward; uncommitted work stays as it is; if interrupted, the same command completes it.", initToneLabel)
	v.hanging(b, "Details:", "--verbose lists every step.", initToneDim)
}
