package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"taba.sh/taba/internal/branding"
	"taba.sh/taba/internal/taba"
)

func adHocChecks(c *taba.Context) []map[string]any {
	if !c.AdHoc || c.Standalone {
		return nil
	}
	n, err := c.AdHocNeighbourhood()
	if err != nil {
		return []map[string]any{{"name": "ad-hoc", "ok": false, "detail": fmt.Sprintf("ad-hoc; the collections beside it cannot be read: %v", err)}}
	}
	parent := filepath.Dir(c.Collection)
	row := map[string]any{"name": "ad-hoc", "ok": true, "detail": "ad-hoc, with no ad-hoc siblings"}
	if group := taba.AdHocCollectionsIn(parent); n.Project != "" {
		row["ok"], row["detail"] = false, fmt.Sprintf("ad-hoc inside the local project at %s → %s", n.Project, branding.Text("{{command}} init --join --dry-run"))
	} else if len(group) > 1 {
		row["ok"], row["detail"] = false, fmt.Sprintf("ad-hoc, one of %d ad-hoc collections in %s that promotion takes together (%s) → %s", len(group), parent, strings.Join(group, ", "), branding.Text("{{command}} init --promote --dry-run"))
	}
	checks := []map[string]any{row}
	if row := secretsRootCheck(c, n); row != nil {
		checks = append(checks, row)
	}
	return checks
}

func secretsRootCheck(c *taba.Context, n taba.AdHocNeighbourhood) map[string]any {
	if n.Shared == "" || n.Secrets == n.Shared {
		return nil
	}
	self := filepath.Base(c.Collection)
	next := "name the shared folder as its [secrets].root or promote the collections together"
	detail := fmt.Sprintf("%s uses %s, not the shared %s: it misses the credentials kept there; %s", self, n.Secrets, n.Shared, next)
	if _, err := os.Stat(n.Secrets); errors.Is(err, fs.ErrNotExist) {
		root := n.Secrets
		if c.Config.Secrets.Root == "" {
			root = "default " + root
		}
		detail = fmt.Sprintf("%s has no secrets root (%s does not exist): it gets none of the credentials in the shared folder %s; %s", self, root, n.Shared, next)
	}
	return map[string]any{"name": "secrets-root", "ok": false, "detail": detail}
}

func adHocFolderChecks(dir string) []doctorCheck {
	found := taba.AdHocCollectionsIn(dir)
	if len(found) == 0 {
		return nil
	}
	plan, err := taba.DetectInit(dir)
	if err != nil {
		return nil
	}
	next := "promote them together into a local project in this folder → " + branding.Text("{{command}} init --promote --dry-run")
	if plan.Offers(taba.InitJoin) {
		next = "join them to this project → " + branding.Text("{{command}} init --join --dry-run")
	} else if !plan.Offers(taba.InitPromote) {
		return nil
	}
	return []doctorCheck{{Name: "ad-hoc", Detail: fmt.Sprintf("not a collection; this folder holds %d ad-hoc collections (%s): %s", len(found), strings.Join(found, ", "), next)}}
}
