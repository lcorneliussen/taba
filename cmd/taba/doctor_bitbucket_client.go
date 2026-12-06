package main

import "taba.sh/taba/internal/taba"

// bitbucketClientCheck reports the Bitbucket client selection for migrated
// reads. It is advisory: doctor's result does not depend on it. It reads local
// configuration and, only when TWG is selected, the TWG version; it makes no
// forge, account or credential request.
func bitbucketClientCheck(c *taba.Context) map[string]any {
	ok, detail := taba.BitbucketClientReport(c.ConfigRoot)
	return map[string]any{"name": "bitbucket-client", "ok": ok, "detail": detail}
}
