package main

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

var (
	workClaimRecord  = regexp.MustCompile(`^(Claim|Edit): session-([1-9][0-9]*)\. <!-- work-claim:v1 actor=([1-9][0-9]*) revision=([1-9][0-9]*) --> State: (claimed|released)\. Expires: (\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ)$`)
	manualClaimStart = regexp.MustCompile(`(?i)^(?:work )?claim(?: \(advisory\))?:`)
	manualReleased   = regexp.MustCompile(`(?i)^released(?:\.(?: Expires: \S+)?| [—–-] .+)$`)
	stateSplit       = regexp.MustCompile(`(?i)\bState:`)
)

const workClaimMarker = "<!-- work-claim:"

func workflowBot(login string) bool {
	return login == "github-actions" || login == "github-actions[bot]" || login == "app/github-actions"
}

func writerRole(role string) bool {
	switch role {
	case "OWNER", "MEMBER", "COLLABORATOR", "":
		return true
	}
	return false
}

func ClaimBlock(comments []Comment, now time.Time, leases map[string]bool) string {
	var records []string
	active := ""
	for _, c := range comments {
		body := strings.TrimSpace(c.Body)
		if workflowBot(c.Author) {
			if !strings.Contains(body, workClaimMarker) && !strings.HasPrefix(body, "Claim: session-") && !strings.HasPrefix(body, "Edit: session-") {
				continue
			}
			m := workClaimRecord.FindStringSubmatch(body)
			if m == nil {
				return "an unrecognized workflow claim record; inspect it before writing"
			}
			records = append(records, m[2])
			expires, err := time.Parse(time.RFC3339, m[6])
			if err != nil {
				return "a workflow claim with an unreadable expiry; inspect it before writing"
			}
			switch {
			case m[5] == "released":
			case leases[m[2]]:
			case !expires.After(now):
				active = fmt.Sprintf("an expired %s lease session-%s: check that writer before writing", strings.ToLower(m[1]), m[2])
			default:
				active = fmt.Sprintf("an active %s lease session-%s until %s", strings.ToLower(m[1]), m[2], m[6])
			}
			continue
		}
		if !manualClaimStart.MatchString(body) || !writerRole(c.Role) {
			continue
		}
		parts := stateSplit.Split(body, -1)
		if len(parts) < 2 || !manualReleased.MatchString(strings.TrimSpace(parts[len(parts)-1])) {
			return "a manual claim comment that does not end with 'State: released.'"
		}
	}
	if len(records) > 1 {
		return "several workflow claim records; reconcile them before writing"
	}
	return active
}
