package main

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

type Git struct{ Dir string }

func (g Git) output(args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", g.Dir}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

func (g Git) IsAncestor(commit, ref string) (bool, error) {
	err := exec.Command("git", "-C", g.Dir, "merge-base", "--is-ancestor", commit, ref).Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		return false, nil
	default:
		return false, fmt.Errorf("git merge-base --is-ancestor %s %s: %w", commit, ref, err)
	}
}

func (g Git) Resolve(rev string) (string, error) {
	out, err := g.output("rev-parse", "--verify", "--end-of-options", rev+"^{commit}")
	return strings.TrimSpace(out), err
}

func (g Git) Tree(commit string) (string, error) {
	out, err := g.output("rev-parse", "--verify", "--end-of-options", commit+"^{tree}")
	return strings.TrimSpace(out), err
}

func (g Git) Parents(commit string) ([]string, error) {
	out, err := g.output("rev-list", "--parents", "-n", "1", commit)
	if err != nil {
		return nil, err
	}
	fields := strings.Fields(out)
	if len(fields) == 0 {
		return nil, fmt.Errorf("no commit %s", commit)
	}
	return fields[1:], nil
}

type Change struct {
	Status string
	Path   string
}

func (g Git) Changes(from, to string) ([]Change, error) {
	out, err := g.output("diff", "--no-renames", "--name-status", "-z", from, to, "--")
	if err != nil {
		return nil, err
	}
	fields := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	var changes []Change
	for i := 0; i+1 < len(fields); i += 2 {
		changes = append(changes, Change{Status: fields[i], Path: fields[i+1]})
	}
	return changes, nil
}

func (g Git) Show(commit, path string) (string, error) {
	return g.output("show", commit+":"+path)
}

func CheckNotesChanges(r Release, changes []Change) error {
	added := false
	for _, c := range changes {
		switch {
		case c.Path == r.Notes && c.Status == "A":
			added = true
		case c.Path == r.Notes && c.Status == "M":
			return fmt.Errorf("%s already exists before the release notes change", r.Notes)
		case r.Kind == kindStable && c.Status == "D" && strings.HasPrefix(c.Path, notesDir+"/unreleased/") && strings.HasSuffix(c.Path, ".md"):
		default:
			return fmt.Errorf("the release notes change may only add %s%s; it %s %s", r.Notes, map[bool]string{true: " and remove unreleased fragments"}[r.Kind == kindStable], changeVerb(c.Status), c.Path)
		}
	}
	if !added {
		return fmt.Errorf("the release notes change does not add %s", r.Notes)
	}
	return nil
}

func changeVerb(status string) string {
	switch status {
	case "A":
		return "adds"
	case "D":
		return "deletes"
	case "M":
		return "modifies"
	case "T":
		return "changes the type of"
	}
	return "changes"
}

func CheckNotesHeading(r Release, text string) error {
	heading, _, _ := strings.Cut(text, "\n")
	if heading != "# taba "+r.Version {
		return fmt.Errorf("%s starts with %q, not '# taba %s'", r.Notes, heading, r.Version)
	}
	return nil
}
