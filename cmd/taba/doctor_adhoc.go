package main

import (
	"fmt"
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
	row := map[string]any{"name": "ad-hoc", "ok": true, "detail": "ad-hoc, with no ad-hoc siblings sharing repositories or a secrets root"}
	if related := n.Related(); n.Project != "" {
		row["ok"], row["detail"] = false, fmt.Sprintf("ad-hoc inside the local project at %s → %s", n.Project, branding.Text("{{command}} init --join --dry-run"))
	} else if len(related) > 0 {
		row["ok"], row["detail"] = false, fmt.Sprintf("ad-hoc, with %d ad-hoc siblings sharing repositories or a secrets root (%s) → %s", len(related), strings.Join(related, ", "), branding.Text("{{command}} init --promote --dry-run"))
	}
	checks := []map[string]any{row}
	if apart := n.Apart(filepath.Base(c.Collection)); len(apart) > 0 {
		var details []string
		for _, s := range apart {
			details = append(details, fmt.Sprintf("%s uses %s", s.Name, s.Secrets))
		}
		checks = append(checks, map[string]any{"name": "secrets-root", "ok": false, "detail": fmt.Sprintf("not the shared %s: %s; a collection that does not use the shared folder misses the credentials kept there, so name the shared folder as its [secrets].root or promote the collections together", n.Shared, strings.Join(details, "; "))})
	}
	return checks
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
