package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/taba"
)

// localProjectAt returns the local project that encloses dir, when dir is
// not inside one of the project's collections.
func localProjectAt(dir string) *taba.ProjectContext {
	location, err := taba.DiscoverLocation(dir)
	if err != nil || location.Kind != taba.LocationProject || location.Project.Mode != "local" {
		return nil
	}
	return location.Project
}

// projectPinNotices are the version notices about what the project pins, as
// opposed to what one collection or shell selects and runs.
var projectPinNotices = []string{taba.VersionPinMissing, taba.VersionPinInvalid, taba.VersionLegacyPinConflict, taba.VersionRangeExcludesPin}

// projectVersionCheck reports the CLI release the project pins for its
// collections.
func projectVersionCheck(p *taba.ProjectContext) map[string]any {
	s := p.VersionSelection()
	for _, n := range s.Notices {
		if slices.Contains(projectPinNotices, n.Kind) {
			detail := n.Text
			if n.Next != "" {
				detail += " → " + n.Next
			}
			return map[string]any{"name": "version", "ok": false, "detail": detail, "selection": s}
		}
	}
	detail := fmt.Sprintf("%s pins %s for the project's collections", relativeToProject(p, s.Authority.File), s.Authority.Version)
	if s.Authority.State == "inherited" {
		detail = fmt.Sprintf("%s selects %s; the project's collections inherit it", s.Authority.File, s.Authority.Version)
	}
	return map[string]any{"name": "version", "ok": true, "detail": detail, "selection": s}
}

func relativeToProject(p *taba.ProjectContext, path string) string {
	if !filepath.IsAbs(path) {
		return path
	}
	if rel, err := filepath.Rel(p.Root, path); err == nil && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return path
}

func projectOwnersCheck(p *taba.ProjectContext, repos []taba.Repo) map[string]any {
	owners := p.Owners(repos)
	detail := fmt.Sprintf("%d of %d in .bare", len(owners.Present), len(repos))
	if len(owners.Missing) > 0 {
		detail += fmt.Sprintf("; not cloned yet: %s (the first collection that uses one clones it)", strings.Join(owners.Missing, ", "))
	}
	bare := func(names []string) string {
		paths := make([]string, len(names))
		for i, name := range names {
			paths[i] = filepath.Join(".bare", name+".git")
		}
		return strings.Join(paths, ", ")
	}
	if len(owners.Broken) > 0 {
		detail += fmt.Sprintf("; %s is not a bare Git repository: move it aside, and the first collection that uses it clones it again", bare(owners.Broken))
	}
	if len(owners.Unlisted) > 0 {
		detail += fmt.Sprintf("; %s is not in the registry, so no collection uses it", bare(owners.Unlisted))
	}
	return map[string]any{"name": "owners", "ok": len(owners.Broken) == 0, "detail": detail, "owners": owners}
}

func projectSecretsCheck(p *taba.ProjectContext) map[string]any {
	scope, err := p.SecretsRoot()
	if err != nil {
		return map[string]any{"name": "secrets-root", "ok": false, "detail": err.Error()}
	}
	detail := scope.Root + ", shared by the project's collections"
	if _, err := os.Stat(scope.Root); err != nil {
		detail = scope.Root + " does not exist yet; collections get no secrets from it until it does"
	}
	return map[string]any{"name": "secrets-root", "ok": true, "detail": detail, "root": scope.Root}
}

// runningNotices compare a selection with the running CLI. At the project
// root that is the root's CLI, not the one a member's shell runs.
var runningNotices = []string{taba.VersionRunningDiffers, taba.VersionGlobalFallback, taba.VersionRunningOutsideRange, taba.VersionDevBuild}

// projectMemberCheck sums up one member collection: whether it opens, its
// CLI selection and the conventions it still uses. Its own doctor has the
// rest.
func projectMemberCheck(dir string) map[string]any {
	name := filepath.Base(dir)
	row := map[string]any{"name": "member " + name, "collection": dir, "ok": true}
	c, err := taba.OpenCollection(dir)
	if err != nil {
		row["ok"], row["state"], row["detail"] = false, "problem", "cannot be opened: "+err.Error()
		return row
	}
	var problems []string
	state := ""
	for _, n := range c.VersionSelection().Drift() {
		if !slices.Contains(runningNotices, n.Kind) {
			problems, state = append(problems, "version: "+n.Text), "drift"
			break
		}
	}
	findings, err := c.ConventionFindings()
	if err != nil {
		problems, state = append(problems, "conventions not checked: "+err.Error()), "problem"
	} else if n := actionableFindings(collectionFindings(findings)); n > 0 {
		problems = append(problems, fmt.Sprintf("%d convention(s) to migrate", n))
		if state == "" {
			state = "migrate"
		}
	}
	if len(problems) == 0 {
		row["detail"] = "version ok, nothing to migrate"
		return row
	}
	row["ok"], row["state"] = false, state
	row["detail"] = strings.Join(problems, "; ") + branding.Text(" → {{command}} doctor in "+name)
	return row
}

// collectionFindings leaves out the project configuration's findings, which
// every member shares and the project rows report once.
func collectionFindings(findings []taba.ConventionFinding) []taba.ConventionFinding {
	var own []taba.ConventionFinding
	for _, f := range findings {
		if f.Area != "harness" {
			own = append(own, f)
		}
	}
	return own
}

// runProjectDoctor checks a local project from its root: its registry, the
// owners in .bare, the shared secrets root, the CLI pin, its configuration's
// conventions and each member collection.
func runProjectDoctor(p *taba.ProjectContext, asJSON bool) error {
	checks := []map[string]any{{"name": "project", "ok": true, "detail": "local project at " + p.Root}}
	repos, err := p.Repositories()
	if err != nil {
		checks = append(checks, map[string]any{"name": "registry", "ok": false, "detail": err.Error()})
	} else {
		checks = append(checks, map[string]any{"name": "registry", "ok": true, "detail": fmt.Sprintf("%d repositories in %s", len(repos), relativeToProject(p, p.RegistryPath))})
		checks = append(checks, projectOwnersCheck(p, repos))
	}
	secrets := projectSecretsCheck(p)
	checks = append(checks, secrets)
	for _, name := range []string{"git", "mise"} {
		path, err := exec.LookPath(name)
		checks = append(checks, map[string]any{"name": name, "ok": err == nil, "detail": path})
	}
	if requires := p.Requires(); requires != "" {
		checks = append(checks, map[string]any{"name": "compatibility", "ok": compatible(requires, version), "detail": fmt.Sprintf("requires %s; running %s", requires, version)})
	}
	checks = append(checks, projectVersionCheck(p))
	findings, err := taba.LocalProjectConventionFindings(p.Root, p.ConfigDir)
	if err != nil {
		return err
	}
	configRoot, _ := secrets["root"].(string)
	findings = append(findings, taba.UserConventionFindings(configRoot)...)
	taba.SortConventionFindings(findings)
	checks = append(checks, conventionsCheck(findings))
	for _, row := range adHocFolderChecks(p.Root) {
		checks = append(checks, map[string]any{"name": row.Name, "ok": row.OK, "detail": row.Detail})
	}
	members, err := taba.LocalProjectMembers(p.Root)
	if err != nil {
		return err
	}
	if len(members) == 0 {
		checks = append(checks, map[string]any{"name": "members", "ok": true, "detail": branding.Text("none yet → {{command}} new <name>")})
	}
	for _, dir := range members {
		checks = append(checks, projectMemberCheck(dir))
	}
	required := []string{"git", "registry", "compatibility", "secrets-root"}
	if !p.WTCCompat() {
		required = append(required, "conventions")
	}
	okay := true
	for _, check := range checks {
		if slices.Contains(required, check["name"].(string)) && !check["ok"].(bool) {
			okay = false
		}
	}
	if asJSON {
		if err := emit(envelope{OK: okay, Data: checks, Summary: "project diagnostics"}, true); err != nil {
			return err
		}
	} else {
		for _, check := range checks {
			state := "ok"
			if !check["ok"].(bool) {
				state = "missing"
				switch check["name"] {
				case "owners", "secrets-root":
					state = "problem"
				case "version":
					state = "drift"
				case "conventions":
					state = "migrate"
				case "ad-hoc":
					state = "advice"
				}
				if s, ok := check["state"].(string); ok {
					state = s
				}
			}
			fmt.Printf("%-15s %-8s %v\n", check["name"], state, check["detail"])
		}
		printConventionSection(os.Stdout, findings)
	}
	if !okay {
		return fmt.Errorf("required checks failed")
	}
	return nil
}
