package taba

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"taba.sh/taba/internal/envcompat"
)

// Status reads PR facts with one of two strategies, chosen per process with
// TABA_STATUS_FORGE_STRATEGY:
//
//   - shared (default): open-PR lists and PR reads shared across panes through
//     the forge cache, admitted by the shared token bucket.
//   - batch: each pane asks for exactly the PRs it shows, one call per
//     Bitbucket repository and one GraphQL query for all GitHub PRs. No
//     bucket: reads go through until the forge answers 429, which pauses that
//     forge for its Retry-After.
const (
	StatusForgeStrategyShared = "shared"
	StatusForgeStrategyBatch  = "batch"
)

func StatusForgeStrategy() string {
	if strings.EqualFold(strings.TrimSpace(envcompat.Getenv("TABA_STATUS_FORGE_STRATEGY")), StatusForgeStrategyBatch) {
		return StatusForgeStrategyBatch
	}
	return StatusForgeStrategyShared
}

type statusForgeUsage struct {
	Minutes      map[string]statusForgeMinute `json:"minutes"`
	Remaining    *int                         `json:"remaining,omitempty"`
	Limit        *int                         `json:"limit,omitempty"`
	RequestCount *int                         `json:"request_count,omitempty"`
	QuotaAt      int64                        `json:"quota_at,omitempty"`
}

type statusForgeMinute struct {
	Admitted    int `json:"admitted,omitempty"`
	Refused     int `json:"refused,omitempty"`
	RateLimited int `json:"rate_limited,omitempty"`
}

// StatusForgeUsageSummary is what a pane shows about one forge.
type StatusForgeUsageSummary struct {
	Forge        string
	Strategy     string
	Admitted     int // reads that went to the forge in the last hour
	Refused      int // reads the bucket or a cooldown held back in the last hour
	RateLimited  int // 429 answers in the last hour
	CoolingUntil time.Time
	Remaining    *int // GitHub: requests left in its hour
	Limit        *int // GitHub: requests allowed in its hour
	RequestCount *int // Bitbucket: its undocumented X-Request-Count, not shown: it jumps between responses
	QuotaAge     time.Duration
	BudgetTokens int // shared strategy: tokens left in the bucket
	BudgetBurst  int
}

type statusUsageEvent int

const (
	statusUsageAdmitted statusUsageEvent = iota
	statusUsageRefused
	statusUsageRateLimited
)

func statusForgeUsageQuotaPath(forge string) string {
	return statusForgeStatePath("usage", forge)
}

func statusForgeUsageCountsPath(forge string) string {
	return filepath.Join(statusForgeCacheDir(), "usage-counts-"+forge+".json")
}

// statusForgeUsageUpdate changes forge's usage record under its lock. Usage
// is a display aid: a failure to record it never affects a read.
func statusForgeUsageUpdate(forge string, recordPath func(string) string, change func(*statusForgeUsage, time.Time)) {
	if forge != "github.com" && forge != "bitbucket.org" {
		return
	}
	if !statusSecureCacheDir(statusForgeCacheDir()) {
		return
	}
	path := recordPath(forge)
	unlock, err := statusLockCacheContext(context.Background(), path)
	if err != nil {
		return
	}
	defer unlock()
	usage := statusReadForgeUsage(path)
	now := statusForgeNow()
	change(&usage, now)
	cutoff := now.Add(-time.Hour).Truncate(time.Minute).Unix()
	for key := range usage.Minutes {
		if minute, err := time.Parse(time.RFC3339, key); err != nil || minute.Unix() < cutoff {
			delete(usage.Minutes, key)
		}
	}
	raw, err := json.Marshal(usage)
	if err != nil {
		return
	}
	_ = statusAtomicWriteContext(context.Background(), path, raw)
}

func statusReadForgeUsage(path string) statusForgeUsage {
	var usage statusForgeUsage
	if raw, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(raw, &usage)
	}
	if usage.Minutes == nil {
		usage.Minutes = map[string]statusForgeMinute{}
	}
	return usage
}

func statusForgeUsageNote(forge string, event statusUsageEvent) {
	statusForgeUsageUpdate(forge, statusForgeUsageCountsPath, func(usage *statusForgeUsage, now time.Time) {
		key := now.UTC().Truncate(time.Minute).Format(time.RFC3339)
		minute := usage.Minutes[key]
		switch event {
		case statusUsageAdmitted:
			minute.Admitted++
		case statusUsageRefused:
			minute.Refused++
		case statusUsageRateLimited:
			minute.RateLimited++
		}
		usage.Minutes[key] = minute
	})
}

// statusForgeUsageQuota records the quota a forge reported on a response.
func statusForgeUsageQuota(forge string, remaining, limit, requestCount *int) {
	if remaining == nil && limit == nil && requestCount == nil {
		return
	}
	statusForgeUsageUpdate(forge, statusForgeUsageQuotaPath, func(usage *statusForgeUsage, now time.Time) {
		if remaining != nil || limit != nil {
			usage.Remaining, usage.Limit = remaining, limit
		}
		if requestCount != nil {
			usage.RequestCount = requestCount
		}
		usage.QuotaAt = now.Unix()
	})
}

// StatusForgeUsages summarizes both forges for display.
func StatusForgeUsages() []StatusForgeUsageSummary {
	var out []StatusForgeUsageSummary
	strategy := StatusForgeStrategy()
	now := statusForgeNow()
	for _, forge := range []string{"bitbucket.org", "github.com"} {
		summary := StatusForgeUsageSummary{Forge: forge, Strategy: strategy}
		if statusSecureCacheDir(statusForgeCacheDir()) {
			counts := statusReadForgeUsage(statusForgeUsageCountsPath(forge))
			cutoff := now.Add(-time.Hour)
			for key, minute := range counts.Minutes {
				if at, err := time.Parse(time.RFC3339, key); err == nil && !at.Before(cutoff.Truncate(time.Minute)) {
					summary.Admitted += minute.Admitted
					summary.Refused += minute.Refused
					summary.RateLimited += minute.RateLimited
				}
			}
			usage := statusReadForgeUsage(statusForgeUsageQuotaPath(forge))
			summary.Remaining, summary.Limit, summary.RequestCount = usage.Remaining, usage.Limit, usage.RequestCount
			if usage.QuotaAt > 0 {
				summary.QuotaAge = now.Sub(time.Unix(usage.QuotaAt, 0))
			}
			if until := statusForgeCoolingUntil(forge); now.Before(until) {
				summary.CoolingUntil = until
			}
			if strategy == StatusForgeStrategyShared {
				burst, every := statusForgeAllowance(forge)
				if burst < 1<<30 {
					summary.BudgetBurst = burst
					summary.BudgetTokens, _ = statusReadForgeBudget(statusForgeStatePath("budget", forge), burst, every, now)
				}
			}
		}
		out = append(out, summary)
	}
	return out
}

// StatusForgeUsageLine is the pane's one-line account of how status reads
// the forges: the strategy, the reads that went through in the last hour,
// the ones held back, 429 answers, and the quota a forge last reported.
// warn is set while a forge is paused, or when reads were held back or
// answered 429 in the last hour.
func StatusForgeUsageLine(summaries []StatusForgeUsageSummary, now time.Time) (line string, warn bool) {
	if len(summaries) == 0 {
		return "", false
	}
	parts := []string{"forge " + summaries[0].Strategy}
	for _, s := range summaries {
		name := "Bitbucket"
		if s.Forge == "github.com" {
			name = "GitHub"
		}
		var facts []string
		if !s.CoolingUntil.IsZero() {
			facts = append(facts, "rate-limited, paused until "+s.CoolingUntil.Local().Format("15:04"))
			warn = true
		}
		if s.BudgetBurst > 0 {
			facts = append(facts, fmt.Sprintf("%d/%d tokens", max(0, s.BudgetTokens), s.BudgetBurst))
		}
		facts = append(facts, fmt.Sprintf("%d calls/h", s.Admitted))
		if s.Refused > 0 {
			facts = append(facts, fmt.Sprintf("%d held back", s.Refused))
			warn = true
		}
		if s.RateLimited > 0 {
			facts = append(facts, fmt.Sprintf("%d×429", s.RateLimited))
			warn = true
		}
		if s.QuotaAge < time.Hour {
			switch {
			case s.Remaining != nil && s.Limit != nil:
				facts = append(facts, fmt.Sprintf("%d/%d left", *s.Remaining, *s.Limit))
			case s.Limit != nil:
				facts = append(facts, fmt.Sprintf("limit %d/h", *s.Limit))
			}
		}
		if s.Admitted == 0 && s.Refused == 0 && s.RateLimited == 0 && s.CoolingUntil.IsZero() && s.Remaining == nil {
			continue
		}
		parts = append(parts, name+" "+strings.Join(facts, ", "))
	}
	return strings.Join(parts, " · "), warn
}
