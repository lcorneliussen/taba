package taba

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	statusOpenListLimit = 100
	statusGHOpenFields  = "number,title,state,isDraft,updatedAt,reviewDecision,mergeStateStatus,mergeable,baseRefName,headRefName,headRefOid,statusCheckRollup,reviewRequests,latestReviews"
)

type statusOpenPR struct {
	Number      string          `json:"number"`
	Branch      string          `json:"branch"`
	Fingerprint string          `json:"fingerprint"`
	Raw         json.RawMessage `json:"raw"`
	Started     time.Time       `json:"-"`
}

// statusOpenList is one repository's open pull requests, shared by every
// pane for statusOpenListAge: the only routine status read of its PRs where
// the host has a list. A Bitbucket host without a REST credential reads each
// PR by number instead (statusEnrichRecordMetadataContext).
type statusOpenList struct {
	prs       map[string]statusOpenPR
	truncated bool      // more PRs are open than the list holds
	started   time.Time // when the list read began
	live      bool      // read by this status operation
	// refused is set when older bytes were served after a refused read; such
	// a list is not current, and a PR's absence from it means nothing.
	refused statusRefusal
}

func statusOpenPRsContext(ctx context.Context, forge, slug string) (map[string]statusOpenPR, bool, error) {
	list, err := statusOpenListContext(ctx, forge, slug)
	return list.prs, list.truncated, err
}

// statusOpenListContext reads the shared list: a cache entry within its age,
// or one read under the shared budget.
func statusOpenListContext(ctx context.Context, forge, slug string) (statusOpenList, error) {
	raw, live, refused, err := statusFetchSharedAdmissionContext(ctx, "openprs", forge, slug, "open", func() ([]byte, error) {
		return statusFetchOpenListContext(ctx, StatusRefreshBackground, forge, slug)
	})
	if err != nil {
		return statusOpenList{refused: refused}, err
	}
	list, err := statusDecodeOpenList(raw)
	list.live, list.refused = live, refused
	return list, err
}

// statusOpenListReadContext reads the list again before its age is up, at
// most once per status operation: for an explicit refresh, and for a PR the
// cached list may predate. The read replaces the shared entry for every pane.
// A list another pane began reading after the given time stands in for the
// read.
func statusOpenListReadContext(ctx context.Context, intent StatusRefreshIntent, forge, slug string, after time.Time) (statusOpenList, error) {
	ctx = statusAuthOperation(ctx)
	raw, err := statusOperationShared(ctx, "openprs-read\x00"+forge+"\x00"+slug, func() ([]byte, error) {
		unlock, err := statusLockCacheContext(ctx, statusForgeEntryPathContext(ctx, "openprs", forge, slug, "open"))
		if err != nil {
			return nil, err
		}
		defer unlock()
		if raw, ok := statusReadForgeEntryAnyContext(ctx, "openprs", forge, slug, "open"); ok {
			if list, err := statusDecodeOpenList(raw); err == nil && list.started.After(after) {
				return raw, nil
			}
		}
		started := time.Now()
		raw, _, refused, err := statusWithForgeAdmissionContext(ctx, intent, forge, nil, func() ([]byte, error) {
			return statusFetchOpenListContext(ctx, intent, forge, slug)
		})
		if err != nil && refused.reason == "provider-cooldown" {
			// A rate-limited read is a cooldown with its retry time.
			return nil, &statusAdmissionError{cause: errForgeCooling, retry: refused.retry}
		}
		if err != nil {
			return nil, err
		}
		if !statusResourceWriteSince(ctx, "openprs", forge, slug, "open", raw, started) {
			if winner, ok := statusReadForgeEntryAnyContext(ctx, "openprs", forge, slug, "open"); ok {
				return winner, nil
			}
		}
		return raw, ctx.Err()
	})
	if err != nil {
		return statusOpenList{}, err
	}
	list, err := statusDecodeOpenList(raw)
	list.live = true
	return list, err
}

// statusFetchOpenListContext reads a list; a Bitbucket list's later pages
// are admitted with the same intent as its first.
func statusFetchOpenListContext(ctx context.Context, intent StatusRefreshIntent, forge, slug string) ([]byte, error) {
	ctx = statusProfileKind(ctx, statusCallOpenPRs)
	switch forge {
	case "github.com":
		return statusFetchGHOpenListContext(ctx, slug)
	case "bitbucket.org":
		return statusFetchBBOpenListContext(ctx, intent, slug)
	}
	return nil, fmt.Errorf("unsupported forge")
}

func statusDecodeOpenList(raw []byte) (statusOpenList, error) {
	prs, truncated, started, err := statusParseOpenPRs(raw)
	if err != nil {
		return statusOpenList{}, err
	}
	list := statusOpenList{prs: make(map[string]statusOpenPR, len(prs)), truncated: truncated, started: started}
	for _, pr := range prs {
		if pr.Number != "" {
			pr.Started = started
			list.prs[pr.Number] = pr
		}
	}
	return list, nil
}

func statusParseOpenPRs(raw []byte) ([]statusOpenPR, bool, time.Time, error) {
	var body struct {
		PRs       []statusOpenPR `json:"prs"`
		Truncated bool           `json:"truncated"`
		Started   int64          `json:"started"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, false, time.Time{}, err
	}
	return body.PRs, body.Truncated, time.Unix(0, body.Started), nil
}

func statusEncodeOpenPRs(prs []statusOpenPR, truncated bool, started time.Time) ([]byte, error) {
	return json.Marshal(struct {
		PRs       []statusOpenPR `json:"prs"`
		Truncated bool           `json:"truncated"`
		Started   int64          `json:"started"`
	}{PRs: prs, Truncated: truncated, Started: started.UnixNano()})
}

var statusBeforeOpenPublish func()

func statusDetailFromOpenItem(record PRRecord, slug, forge string, item statusOpenPR) (statusPRDetail, bool, bool) {
	return statusDetailFromOpenItemContext(context.Background(), record, slug, forge, item)
}

func statusDetailFromOpenItemContext(ctx context.Context, record PRRecord, slug, forge string, item statusOpenPR) (statusPRDetail, bool, bool) {
	ctx = statusAuthOperation(ctx)
	// Within statusMergedCacheAge, a changed list fingerprint cannot reopen a
	// retained merge, even while its merge time or checks are still being collected.
	if known, ok := statusResourceRetainedMerge(ctx, record, slug, forge); ok {
		return known, true, true
	}
	if stamp, ok := statusReadForgeEntryAnyContext(ctx, "stamp", forge, slug, record.Number); ok && string(stamp) == item.Fingerprint {
		if cached, ok := statusReadForgeEntryAnyContext(ctx, "pr", forge, slug, record.Number); ok {
			if detail, err := statusParseForgeDetail(forge, cached, record); err == nil {
				return detail, true, true
			}
		}
	}
	detail, err := statusParseForgeDetail(forge, item.Raw, record)
	if err != nil {
		return statusPRDetail{}, false, false
	}
	if statusBeforeOpenPublish != nil {
		statusBeforeOpenPublish()
	}
	publication, err := statusWriteForgeEntrySinceObservedContext(ctx, "pr", forge, slug, record.Number, item.Raw, item.Started, item.Started)
	if err != nil {
		if publication.Written || publication.Retained {
			if known, ok := statusResourceObservedDetail(ctx, record, slug, forge, 365*24*time.Hour); ok {
				known.Freshness = "unavailable"
				return known, true, false
			}
		}
		return statusDeferredDetail(record), true, false
	}
	if !publication.Written {
		if cached, ok := statusResourceObservedDetail(ctx, record, slug, forge, 365*24*time.Hour); ok {
			statusResourceWriteEntry(ctx, "stamp", forge, slug, record.Number, []byte(item.Fingerprint))
			return cached, true, true
		}
	}
	statusResourceWriteEntry(ctx, "stamp", forge, slug, record.Number, []byte(item.Fingerprint))
	return statusObserveAt(detail, item.Started, "open-list", forge), true, false
}

type statusGHListItem struct {
	Number            int               `json:"number"`
	Title             string            `json:"title"`
	State             string            `json:"state"`
	IsDraft           bool              `json:"isDraft"`
	UpdatedAt         string            `json:"updatedAt"`
	ReviewDecision    string            `json:"reviewDecision"`
	MergeStateStatus  string            `json:"mergeStateStatus"`
	Mergeable         string            `json:"mergeable"`
	HeadRefName       string            `json:"headRefName"`
	ReviewRequests    []json.RawMessage `json:"reviewRequests"`
	LatestReviews     []json.RawMessage `json:"latestReviews"`
	StatusCheckRollup []struct {
		Conclusion string `json:"conclusion"`
		State      string `json:"state"`
		Status     string `json:"status"`
	} `json:"statusCheckRollup"`
}

func (p statusGHListItem) fingerprint() string {
	var checks strings.Builder
	for i, check := range p.StatusCheckRollup {
		if i > 0 {
			checks.WriteByte(',')
		}
		checks.WriteString(check.Status)
		checks.WriteByte(':')
		if check.Conclusion != "" {
			checks.WriteString(check.Conclusion)
		} else {
			checks.WriteString(check.State)
		}
	}
	return strings.Join([]string{
		p.UpdatedAt,
		strings.ToUpper(p.State),
		strconv.FormatBool(p.IsDraft),
		strings.ToUpper(p.ReviewDecision),
		p.MergeStateStatus,
		p.Mergeable,
		strconv.Itoa(len(p.ReviewRequests)),
		strconv.Itoa(len(p.LatestReviews)),
		checks.String(),
		p.Title,
	}, "|")
}

func statusFetchGHOpenListContext(ctx context.Context, slug string) ([]byte, error) {
	started := time.Now()
	raw, err := statusJSONContext(ctx, "gh", "pr", "list", "--repo", slug, "--state", "open", "--limit", strconv.Itoa(statusOpenListLimit+1), "--json", statusGHOpenFields)
	if err != nil {
		return nil, err
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("GitHub pull request list JSON: %w", err)
	}
	prs := make([]statusOpenPR, 0, len(items))
	for _, rawItem := range items {
		var item statusGHListItem
		if json.Unmarshal(rawItem, &item) != nil || item.Number == 0 {
			continue
		}
		prs = append(prs, statusOpenPR{
			Number:      fmt.Sprint(item.Number),
			Branch:      item.HeadRefName,
			Fingerprint: item.fingerprint(),
			Raw:         rawItem,
		})
	}
	// One item past the limit shows that more PRs are open than the list holds.
	return statusEncodeOpenPRs(prs, len(items) > statusOpenListLimit, started)
}

type statusBBListItem struct {
	ID           int    `json:"id"`
	State        string `json:"state"`
	Draft        bool   `json:"draft"`
	Title        string `json:"title"`
	UpdatedOn    string `json:"updated_on"`
	CommentCount int    `json:"comment_count"`
	TaskCount    int    `json:"task_count"`
	Source       struct {
		Commit struct {
			Hash string `json:"hash"`
		} `json:"commit"`
		Branch struct {
			Name string `json:"name"`
		} `json:"branch"`
	} `json:"source"`
	Destination struct {
		Commit struct {
			Hash string `json:"hash"`
		} `json:"commit"`
		Branch struct {
			Name string `json:"name"`
		} `json:"branch"`
	} `json:"destination"`
	Participants []struct {
		Approved bool   `json:"approved"`
		State    string `json:"state"`
	} `json:"participants"`
}

func (p statusBBListItem) fingerprint() string {
	approved, changes := 0, 0
	for _, participant := range p.Participants {
		if participant.Approved {
			approved++
		}
		if strings.EqualFold(participant.State, "changes_requested") {
			changes++
		}
	}
	return strings.Join([]string{
		p.UpdatedOn,
		strconv.Itoa(p.CommentCount),
		strconv.Itoa(p.TaskCount),
		strings.ToUpper(p.State),
		strconv.FormatBool(p.Draft),
		strconv.Itoa(approved),
		strconv.Itoa(changes),
		p.Destination.Branch.Name,
		p.Source.Commit.Hash,
		p.Destination.Commit.Hash,
		p.Title,
	}, "|")
}

func statusFetchBBOpenListContext(ctx context.Context, intent StatusRefreshIntent, slug string) ([]byte, error) {
	started := time.Now()
	user, pass, err := bitbucketRESTCredentials(ctx, slug)
	if err != nil {
		return nil, err
	}
	parts := strings.SplitN(slug, "/", 2)
	if len(parts) != 2 {
		return nil, fmt.Errorf("invalid Bitbucket repository slug")
	}
	fields := "values.id,values.updated_on,values.comment_count,values.task_count,values.state,values.draft,values.title,values.source.branch.name,values.source.commit.hash,values.destination.branch.name,values.destination.commit.hash,values.participants.approved,values.participants.state,next"
	query := url.Values{}
	query.Set("state", "OPEN")
	query.Set("pagelen", "50")
	query.Set("fields", fields)
	endpoint := statusBBAPI + "/repositories/" + url.PathEscape(parts[0]) + "/" + url.PathEscape(parts[1]) + "/pullrequests?" + query.Encode()
	var items []statusBBListItem
	seen := map[string]bool{}
	truncated := false
	for page := 0; page < 10 && endpoint != ""; page++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		take := statusTakeForgeToken
		if intent == StatusRefreshForeground {
			take = statusTakeForegroundToken
		}
		if page > 0 && take(ctx, "bitbucket.org") != nil {
			truncated = true
			break
		}
		raw, err := statusBBGETContext(ctx, intent, endpoint, user, pass)
		if err != nil {
			if page == 0 || ctx.Err() != nil {
				return nil, err
			}
			if statusRateLimited(err) {
				statusForgeCool("bitbucket.org", statusRetryAfter(err))
			}
			truncated = true
			break
		}
		var body struct {
			Values []statusBBListItem `json:"values"`
			Next   string             `json:"next"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			return nil, fmt.Errorf("Bitbucket pull request list JSON: %w", err)
		}
		items = append(items, body.Values...)
		more := body.Next != "" && len(body.Values) > 0 && !seen[body.Next] && statusSameOrigin(endpoint, body.Next)
		if !more {
			break
		}
		if page == 9 {
			truncated = true
			break
		}
		seen[body.Next] = true
		endpoint = body.Next
	}
	prs := make([]statusOpenPR, 0, len(items))
	for _, item := range items {
		if item.ID == 0 {
			continue
		}
		rawItem, err := json.Marshal(item)
		if err != nil {
			continue
		}
		prs = append(prs, statusOpenPR{
			Number:      fmt.Sprint(item.ID),
			Branch:      item.Source.Branch.Name,
			Fingerprint: item.fingerprint(),
			Raw:         rawItem,
		})
	}
	return statusEncodeOpenPRs(prs, truncated, started)
}

func statusFetchBBBranchContext(ctx context.Context, slug, branch string) ([]byte, error) {
	ctx = statusProfileKind(ctx, statusCallBranch)
	user, pass, err := bitbucketRESTCredentials(ctx, slug)
	if err != nil {
		return nil, err
	}
	parts := strings.SplitN(slug, "/", 2)
	if len(parts) != 2 {
		return nil, fmt.Errorf("invalid Bitbucket repository slug")
	}
	query := url.Values{}
	query.Set("state", "OPEN")
	query.Set("pagelen", "10")
	query.Set("fields", "values.id,values.source.branch.name")
	query.Set("q", `source.branch.name="`+statusBBQueryString(branch)+`"`)
	endpoint := statusBBAPI + "/repositories/" + url.PathEscape(parts[0]) + "/" + url.PathEscape(parts[1]) + "/pullrequests?" + query.Encode()
	return statusBBGETContext(ctx, StatusRefreshBackground, endpoint, user, pass)
}

func statusBBQueryString(value string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(value)
}

func statusParseBBBranchList(raw []byte, branch string) (string, error) {
	var body struct {
		Values []struct {
			ID     int `json:"id"`
			Source struct {
				Branch struct {
					Name string `json:"name"`
				} `json:"branch"`
			} `json:"source"`
		} `json:"values"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return "", err
	}
	for _, pr := range body.Values {
		if pr.ID > 0 && pr.Source.Branch.Name == branch {
			return fmt.Sprint(pr.ID), nil
		}
	}
	return "", nil
}

// The caller pays for the initial/page request. Each redirect is another
// forge read and takes its own token from the shared bucket.
func statusBBGET(endpoint, user, pass string) ([]byte, error) {
	return statusBBGETContext(context.Background(), StatusRefreshBackground, endpoint, user, pass)
}

func statusBBGETContext(parent context.Context, intent StatusRefreshIntent, endpoint, user, pass string) ([]byte, error) {
	return statusBBGETWithOptionsContext(parent, intent, endpoint, user, pass, false)
}

// statusBBGETWithOptionsContext is one request, redirects included, and so
// one REST call in the status profile.
func statusBBGETWithOptionsContext(parent context.Context, intent StatusRefreshIntent, endpoint, user, pass string, empty404 bool) ([]byte, error) {
	done := statusProfileForgeCall(parent, statusClientREST)
	raw, err := statusBBGETRequestContext(parent, intent, endpoint, user, pass, empty404)
	done(err)
	return raw, err
}

// statusBBGETRequestContext reads one endpoint; empty404 maps a 404 response
// to an empty values page.
func statusBBGETRequestContext(parent context.Context, intent StatusRefreshIntent, endpoint, user, pass string, empty404 bool) ([]byte, error) {
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	origin := endpoint
	for dispatched := 0; ; dispatched++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil || request.URL.User != nil || (request.URL.Scheme != "http" && request.URL.Scheme != "https") {
			return nil, fmt.Errorf("invalid Bitbucket API request")
		}
		if user == "" {
			// A host read credential (#471): one repository's token, sent
			// only on this same-origin request.
			request.Header.Set("Authorization", "Bearer "+pass)
		} else {
			request.SetBasicAuth(user, pass)
		}
		request.Header.Set("Accept", "application/json")
		response, err := client.Do(request)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			// net/http errors can include a credential-bearing URL or Location. Never
			// expose those values through status diagnostics: only the class of
			// failure (TLS, timeout, network) is kept, as fixed text.
			return nil, bitbucketTransportFailure(err)
		}
		switch response.StatusCode {
		case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
			location, err := response.Location()
			response.Body.Close()
			if err != nil || location.User != nil || !statusSameOrigin(origin, location.String()) {
				return nil, fmt.Errorf("unsafe Bitbucket API redirect")
			}
			if dispatched >= 9 {
				return nil, fmt.Errorf("Bitbucket API redirect limit reached")
			}
			if intent == StatusRefreshForeground {
				if err := statusTakeForegroundToken(ctx, "bitbucket.org"); err != nil {
					return nil, err
				}
			} else if err := statusTakeForgeToken(ctx, "bitbucket.org"); err != nil {
				return nil, err
			}
			endpoint = location.String()
			continue
		}
		statusBBNoteQuota(response.Header)
		raw, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
		response.Body.Close()
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("Bitbucket API response read failed")
		}
		if empty404 && response.StatusCode == http.StatusNotFound {
			// Map a pipelines 404 to an empty page. The caller caches that answer
			// so a repeated refresh can reuse it without another request.
			return []byte(`{"values":[]}`), nil
		}
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			// The response body is not echoed: only the status line is kept. A
			// 429 keeps the Retry-After it was sent, for whichever read it
			// answers, so the shared cooldown lasts as long as the forge asked.
			if response.StatusCode == http.StatusTooManyRequests {
				if retry, err := strconv.Atoi(response.Header.Get("Retry-After")); err == nil && retry > 0 {
					return nil, fmt.Errorf("Bitbucket API returned 429; Retry-After: %d", retry)
				}
			}
			if empty404 {
				return nil, &bitbucketHTTPError{response.StatusCode, fmt.Sprintf("Bitbucket pipelines API returned %s", response.Status)}
			}
			return nil, &bitbucketHTTPError{response.StatusCode, fmt.Sprintf("Bitbucket pull request list API returned %s", response.Status)}
		}
		return raw, nil
	}
}

func statusSameOrigin(left, right string) bool {
	a, errA := url.Parse(left)
	b, errB := url.Parse(right)
	if errA != nil || errB != nil || a.Host == "" || b.Host == "" {
		return false
	}
	return a.Scheme == b.Scheme && strings.EqualFold(a.Host, b.Host)
}

// statusBBNoteQuota records what Bitbucket said about the user's hourly
// quota: X-RateLimit-Limit where it is sent (Atlassian documents it for
// access tokens; an API-token login was observed without it), and the
// undocumented X-Request-Count.
func statusBBNoteQuota(header http.Header) {
	number := func(name string) *int {
		if n, err := strconv.Atoi(strings.TrimSpace(header.Get(name))); err == nil && n >= 0 {
			return &n
		}
		return nil
	}
	statusForgeUsageQuota("bitbucket.org", nil, number("X-RateLimit-Limit"), number("X-Request-Count"))
}
