package taba

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// statusReaderExecutor is how the scheduled reader reads a request another
// pane registered: the read that pane would have made, in the reader's own
// operation and credential context (statusReaderScope has matched it). after,
// when set, runs once the read is published. A kind or key the reader cannot
// rebuild has no executor; its request waits for its own pane to serve it.
func statusReaderExecutor(ctx context.Context, req statusReadRequest) (fetch func() ([]byte, error), after func([]byte, time.Time)) {
	slug, forge, key := req.Slug, req.Forge, req.Key
	switch req.Kind {
	case "openprs":
		if key != "open" {
			return nil, nil
		}
		return func() ([]byte, error) { return statusFetchOpenListContext(ctx, StatusRefreshBackground, forge, slug) }, nil
	case "pr":
		if !prNumber.MatchString(key) {
			return nil, nil
		}
		return func() ([]byte, error) {
			return statusFetchUnlistedPRContext(ctx, PRRecord{Number: key}, slug, forge)
		}, nil
	case "activity":
		number, _, _ := strings.Cut(key, "@")
		if forge != "bitbucket.org" || !prNumber.MatchString(number) {
			return nil, nil
		}
		return func() ([]byte, error) {
			return bitbucketReadPRActivity(statusProfileKind(ctx, statusCallActivity), slug, number)
		}, nil
	case "branch":
		if forge == "github.com" {
			return func() ([]byte, error) {
				return statusFetchGHBranchContext(statusProfileKind(ctx, statusCallBranch), slug, key)
			}, nil
		}
		return func() ([]byte, error) { return statusFetchBBBranchContext(ctx, slug, key) }, nil
	case "build":
		if forge == "github.com" {
			return func() ([]byte, error) {
				return statusFetchGHBuildContext(statusProfileKind(ctx, statusCallBuild), slug, key)
			}, nil
		}
		return statusReaderPipelines(ctx, slug, key), nil
	case "pipelines":
		if forge != "bitbucket.org" || key != "recent" {
			return nil, nil
		}
		return statusReaderPipelines(ctx, slug, ""), func(raw []byte, started time.Time) {
			statusSaveLivePipelinePageContext(ctx, slug, raw, started)
		}
	case "checkhead":
		if forge != "bitbucket.org" || !validCheckHeadPrefix(key) {
			return nil, nil
		}
		return func() ([]byte, error) {
			user, pass, err := bitbucketRESTCredentials(ctx, slug)
			if err != nil {
				return nil, err
			}
			workspace, repo, err := splitBitbucketSlug(slug)
			if err != nil {
				return nil, err
			}
			endpoint := statusBBAPI + "/repositories/" + url.PathEscape(workspace) + "/" + url.PathEscape(repo) + "/commit/" + key
			return statusBBGETContext(statusProfileKind(ctx, statusCallChecks), StatusRefreshBackground, endpoint, user, pass)
		}, nil
	}
	return nil, nil
}

// statusReaderPipelines reads a repository's recent pipelines, or one
// branch's.
func statusReaderPipelines(ctx context.Context, slug, branch string) func() ([]byte, error) {
	return func() ([]byte, error) {
		ctx := statusProfileKind(ctx, statusCallBuild)
		user, pass, err := bitbucketRESTCredentials(ctx, slug)
		if err != nil {
			return nil, err
		}
		workspace, repo, err := splitBitbucketSlug(slug)
		if err != nil {
			return nil, err
		}
		return statusBBPipelinesContext(ctx, workspace, repo, branch, user, pass)
	}
}

// batchFor is the batch head leads, when one Bitbucket read can answer more
// than one request: other settling reads of PRs of the same repository, in
// the same credential context, as many as one query takes. The batch is read
// with the repository's REST credential, so it is formed only when PR
// observations share that credential's context.
func (q *statusReaderQueue) batchFor(ctx context.Context, head statusReadRequest, queued []statusReadRequest, term *statusReaderTermState) []statusReadRequest {
	if head.Kind != "pr" || head.Forge != "bitbucket.org" || head.Tier > statusTierSettling || term.nobatch[head.id] || term.batchMax < 2 || !prNumber.MatchString(head.Key) {
		return nil
	}
	batch := []statusReadRequest{head}
	length := len("id=") + len(head.Key)
	for _, req := range queued {
		if len(batch) >= term.batchMax {
			break
		}
		if req.id == head.id || term.skipped[req.id] || term.nobatch[req.id] || req.Kind != "pr" || req.Forge != head.Forge ||
			req.Slug != head.Slug || req.Scope != head.Scope || req.Tier > statusTierSettling || !prNumber.MatchString(req.Key) {
			continue
		}
		if length+len(" OR id=")+len(req.Key) > statusReaderQueryMax {
			break
		}
		batch = append(batch, req)
		length += len(" OR id=") + len(req.Key)
	}
	if len(batch) < 2 || !statusReaderBatchable(ctx, head.Slug) {
		return nil
	}
	return batch
}

// statusReaderBatchable reports whether a REST read of slug's PRs may stand
// in for their reads by number: the same credential context keys both.
func statusReaderBatchable(ctx context.Context, slug string) bool {
	pr := statusAuthEntry(ctx, "pr", "bitbucket.org", slug)
	list := statusAuthEntry(ctx, "openprs", "bitbucket.org", slug)
	if !pr.known || pr.scope != list.scope {
		return false
	}
	_, _, err := bitbucketRESTCredentials(ctx, slug)
	return err == nil
}

// serveBatch reads a batch of settling Bitbucket PR reads as one query. A PR
// the reply lacks is read on its own later in the term. A query the forge
// refuses as too long or malformed is split in halves; any other failure
// reads each PR on its own.
func (q *statusReaderQueue) serveBatch(ctx context.Context, batch []statusReadRequest, term *statusReaderTermState) (int, statusRefusal, bool) {
	slug := batch[0].Slug
	var held []statusReadRequest
	var unlocks []func()
	defer func() {
		for _, unlock := range unlocks {
			unlock()
		}
	}()
	for _, req := range batch {
		unlock, ok := statusTryLock(statusForgeEntryPathContext(ctx, "pr", "bitbucket.org", slug, req.Key) + ".lock")
		if !ok {
			term.skipped[req.id] = true
			continue
		}
		if since, ok := statusForgeEntrySinceContext(ctx, "pr", "bitbucket.org", slug, req.Key); ok && since.UnixNano() >= req.Asked {
			unlock()
			q.finish(ctx, req, q.locals(req.id), statusReaderResult{served: true}, statusReadAnswer{OK: true})
			continue
		}
		held = append(held, req)
		unlocks = append(unlocks, unlock)
	}
	if len(held) < 2 {
		for _, req := range held {
			term.nobatch[req.id] = true
		}
		return 0, statusRefusal{}, false
	}
	numbers := make([]string, len(held))
	foreign := false
	for i, req := range held {
		numbers[i] = req.Key
		foreign = foreign || len(q.locals(req.id)) == 0
	}
	started := time.Now()
	raw, _, refused, err := statusWithForgeAdmissionContext(statusSettlingContext(ctx), StatusRefreshBackground, "bitbucket.org", nil, func() ([]byte, error) {
		return statusFetchBBPRBatchContext(ctx, slug, numbers)
	})
	if err != nil && (errors.Is(err, errForgeBudget) || errors.Is(err, errForgeCooling) || refused.reason != "" || ctx.Err() != nil) {
		if refused.reason == "" {
			refused = statusRefusalFor(err)
		}
		return 0, refused, true
	}
	if foreign {
		statusProfileFrom(ctx).led()
	}
	var httpErr *bitbucketHTTPError
	if errors.As(err, &httpErr) && (httpErr.status == http.StatusBadRequest || httpErr.status == http.StatusRequestURITooLong) {
		term.batchMax = len(held) / 2
		return 1, statusRefusal{}, false
	}
	values, parseErr := statusParseBBPRBatch(raw)
	if err != nil || parseErr != nil {
		for _, req := range held {
			term.nobatch[req.id] = true
		}
		return 1, statusRefusal{}, false
	}
	for _, req := range held {
		value, ok := values[req.Key]
		if !ok {
			term.nobatch[req.id] = true
			continue
		}
		locals := q.locals(req.id)
		record := PRRecord{Number: req.Key}
		if err := statusCheckUnlistedPR(ctx, record, slug, "bitbucket.org", value); err != nil {
			q.finish(ctx, req, locals, statusReaderResult{served: true, own: true, err: err}, statusReadAnswer{Reason: statusObservationFailure(err).Reason})
			continue
		}
		live := true
		if !statusResourceWriteSince(ctx, "pr", "bitbucket.org", slug, req.Key, value, started) {
			winner, ok := statusReadForgeEntryAnyContext(ctx, "pr", "bitbucket.org", slug, req.Key)
			if !ok {
				err := errors.New("superseding forge observation is unavailable")
				q.finish(ctx, req, locals, statusReaderResult{served: true, own: true, err: err}, statusReadAnswer{Reason: "refresh-failed"})
				continue
			}
			value, live = winner, false
		}
		q.finish(ctx, req, locals, statusReaderResult{served: true, own: true, raw: value, live: live}, statusReadAnswer{OK: true})
	}
	return 1, statusRefusal{}, false
}

// statusBBPRBatchFields are the fields of each PR a batched settling read
// asks for: those statusBBDetail reads except merged_on, as the merge time
// comes from the PR's activity, as for a view that omits it; and
// source.branch.name, which no parser here reads.
const statusBBPRBatchFields = "values.id,values.state,values.draft,values.title,values.updated_on,values.merge_commit.hash," +
	"values.source.commit.hash,values.source.branch.name,values.destination.commit.hash,values.destination.branch.name," +
	"values.participants.approved,values.participants.state"

// statusFetchBBPRBatchContext reads the given PRs of slug, in any state, as
// one query (`q=id=1 OR id=2`). The caller admits it.
func statusFetchBBPRBatchContext(ctx context.Context, slug string, numbers []string) ([]byte, error) {
	ctx = statusProfileKind(ctx, statusCallPR)
	user, pass, err := bitbucketRESTCredentials(ctx, slug)
	if err != nil {
		return nil, err
	}
	workspace, repo, err := splitBitbucketSlug(slug)
	if err != nil {
		return nil, err
	}
	terms := make([]string, len(numbers))
	for i, number := range numbers {
		if !prNumber.MatchString(number) {
			return nil, fmt.Errorf("invalid PR number")
		}
		terms[i] = "id=" + number
	}
	query := url.Values{}
	query.Set("q", strings.Join(terms, " OR "))
	for _, state := range []string{"OPEN", "MERGED", "DECLINED", "SUPERSEDED"} {
		query.Add("state", state)
	}
	query.Set("pagelen", "50")
	query.Set("fields", statusBBPRBatchFields)
	endpoint := statusBBAPI + "/repositories/" + url.PathEscape(workspace) + "/" + url.PathEscape(repo) + "/pullrequests?" + query.Encode()
	return statusBBGETContext(ctx, StatusRefreshBackground, endpoint, user, pass)
}

// statusParseBBPRBatch is each PR of a batched reply, by number, in the
// shape of a single read of that PR, without merged_on
// (statusBBPRBatchFields).
func statusParseBBPRBatch(raw []byte) (map[string][]byte, error) {
	var page struct {
		Values []json.RawMessage `json:"values"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		return nil, fmt.Errorf("Bitbucket pull request batch JSON: %w", err)
	}
	out := make(map[string][]byte, len(page.Values))
	for _, value := range page.Values {
		var pr struct {
			ID int `json:"id"`
		}
		if json.Unmarshal(value, &pr) != nil || pr.ID <= 0 {
			continue
		}
		out[strconv.Itoa(pr.ID)] = value
	}
	return out, nil
}

// serveHeadChecks reads a Bitbucket head's checks as the pane that asked
// would: every page takes its own token, and the evidence is published to
// the shared entry. A page the budget refuses ends the term, and the request
// stays queued. The evidence such a cut-short read published is incomplete
// and, as after a pane's own read, stands until the cache age: a later term
// answers the request from it, and the head is read again after that age.
func (q *statusReaderQueue) serveHeadChecks(ctx context.Context, head statusReadRequest, term *statusReaderTermState) (int, statusRefusal, bool) {
	if head.Forge != "bitbucket.org" || !validCheckHead(head.Key) {
		term.skipped[head.id] = true
		return 0, statusRefusal{}, false
	}
	locals := q.locals(head.id)
	if since, ok := statusForgeEntrySinceContext(ctx, head.Kind, head.Forge, head.Slug, head.Key); ok && since.UnixNano() >= head.Asked {
		q.finish(ctx, head, locals, statusReaderResult{served: true}, statusReadAnswer{OK: true})
		return 0, statusRefusal{}, false
	}
	// A waiter in this process reads with its own direct read, so it keeps
	// that read's outcome: a failure received before its cancellation, or a
	// known failure a newer incomplete read cannot disprove.
	var own *statusReaderLocal
	read := func() error {
		_, err := statusBBHeadChecksContext(statusReaderServingContext(ctx), StatusRefreshBackground, head.Slug, head.Key, false)
		return err
	}
	if len(locals) > 0 && locals[0].fetch != nil {
		own = locals[0]
		read = func() error {
			_, err := own.fetch()
			return err
		}
	}
	err := read()
	if own != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		// The waiter's own cancellation ended the read: it keeps its outcome,
		// and the request stays queued for the other panes.
		own.finish(statusReaderResult{served: true, own: true, err: err})
		term.skipped[head.id] = true
		return 1, statusRefusal{}, false
	}
	if errors.Is(err, errForgeBudget) || errors.Is(err, errForgeCooling) || ctx.Err() != nil {
		refused := statusRefusalFor(err)
		if ctx.Err() != nil {
			refused = statusRefusalFor(ctx.Err())
		}
		if own != nil {
			own.finish(statusReaderResult{served: true, own: true, err: err})
		}
		return 1, refused, true
	}
	if len(locals) == 0 {
		statusProfileFrom(ctx).led()
	}
	// Incomplete evidence is published too; its waiters read it from the
	// cache as the pane's own read would have left it. A read that published
	// nothing since the ask (a lock or publication failure) answers with its
	// reason, so no waiter takes an older entry for this read.
	if since, ok := statusForgeEntrySinceContext(ctx, head.Kind, head.Forge, head.Slug, head.Key); !ok || since.UnixNano() < head.Asked {
		reason := "refresh-failed"
		if err != nil {
			reason = statusObservationFailure(err).Reason
		}
		failed := &statusReaderError{reason: reason}
		q.finish(ctx, head, locals, statusReaderResult{served: true, own: own != nil, err: failed}, statusReadAnswer{Reason: reason})
		return 1, statusRefusal{}, false
	}
	q.finish(ctx, head, locals, statusReaderResult{served: true, own: own != nil, err: err}, statusReadAnswer{OK: true})
	return 1, statusRefusal{}, false
}
