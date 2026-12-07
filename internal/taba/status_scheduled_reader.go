package taba

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
	"taba.sh/taba/internal/retry"
)

// The scheduled reader (#634) is one reader per forge account. A status read
// that the shared cache cannot answer is registered as a request in that
// account's queue instead of racing every other pane for the shared budget.
// Identical requests from any number of panes are one request. The process
// that holds the queue's leader lock serves the queue in priority order
// through the shared budget and publishes each answer to the shared cache;
// the other panes wait a little for their answer and otherwise read the cache
// on their next pass. No daemon runs: leadership is a lock held only while a
// pane serves, and it passes to whichever pane asks next.
//
// Priority, highest first (statusReadTier):
//  1. reads that end a PR's future cost (statusSettlingContext); several on
//     one Bitbucket repository are one batched read (batchFor, serveBatch);
//  2. one open list per repository;
//  3. checks, builds and pipelines of heads that have not settled;
//  4. builds of repositories idle on their base branch.
//
// An explicit refresh (`r`) goes ahead of all of them without the queue: its
// reads are made at once and never wait for the budget.
//
// Only reads in a known credential context are scheduled: their cache is
// shared across panes, and a request names the context it was made in, so a
// reader never answers it with another account's credential. Everything the
// queue holds is bounded: requests expire, the queue has a size limit, and
// answers are kept for a short time only. A pane that exits or crashes leaves
// nothing that needs it: its lock goes with its process, and its requests
// expire or are answered for whoever asks next.

type statusReadTier int

const (
	statusTierSettling statusReadTier = 1 + iota
	statusTierOpenList
	statusTierUnsettled
	statusTierIdleBase
)

const (
	// statusReaderMaxQueued bounds one account's queue.
	statusReaderMaxQueued = 512
	// statusReaderTermReads bounds the reads one term of leadership makes.
	statusReaderTermReads = 64
	// statusReaderAnswerAge is how long an answer stays for its waiters.
	statusReaderAnswerAge = 2 * time.Minute
	// statusReaderBatchMax and statusReaderQueryMax bound one batched
	// Bitbucket read of settling PRs: its IDs and the length of its query.
	statusReaderBatchMax = 25
	statusReaderQueryMax = 900
)

var (
	// statusReaderTerm bounds how long one pane serves the queue at a time.
	statusReaderTerm = 10 * time.Second
	// statusReaderPoll is the first interval a waiter checks for its answer
	// at; it doubles up to statusReaderPollMax.
	statusReaderPoll    = 25 * time.Millisecond
	statusReaderPollMax = 250 * time.Millisecond
)

var errReaderQueueFull = errors.New("scheduled reader queue full")

// statusReadRequest is one registered read: what to read, at which priority,
// and the credential context it may be read in. Asked is when the newest
// waiter asked; an observation published by a read that began after it
// answers the request.
type statusReadRequest struct {
	Version    int            `json:"v"`
	Kind       string         `json:"kind"`
	Forge      string         `json:"forge"`
	Slug       string         `json:"slug"`
	Key        string         `json:"key"`
	Tier       statusReadTier `json:"tier"`
	Scope      string         `json:"scope"`
	Registered int64          `json:"registered"`
	Asked      int64          `json:"asked"`
	Expires    int64          `json:"expires"`
	id         string
}

// statusReadAnswer is what the reader did with a request: answered it, or
// failed with a reason. It never holds response data or error text; the
// observation itself is in the shared cache.
type statusReadAnswer struct {
	At     int64  `json:"at"`
	OK     bool   `json:"ok"`
	Reason string `json:"reason,omitempty"`
}

// statusReaderQueue is one forge account's queue directory.
type statusReaderQueue struct {
	dir   string
	forge string
}

// statusReaderResult is a waiter's outcome. served means the reader answered
// the request; raw and live are set when the waiter's own fetch made the
// read, as statusWithForgeAdmissionContext would return them. A request not
// served is still queued, and refused says why it was not served yet.
type statusReaderResult struct {
	served  bool
	own     bool
	raw     []byte
	live    bool
	refused statusRefusal
	err     error
}

// statusReaderError is a read the reader made for another pane and that
// failed. Only the reason crosses between panes.
type statusReaderError struct{ reason string }

func (e *statusReaderError) Error() string { return "scheduled read failed: " + e.reason }

func (e *statusReaderError) Unwrap() error {
	switch e.reason {
	case "shared-budget":
		return errForgeBudget
	case "provider-cooldown":
		return errForgeCooling
	}
	return nil
}

// statusReaderKinds are the cache kinds the reader serves. A request from
// another pane is read with statusReaderExecutor; one from this process is
// read with its caller's own fetch.
var statusReaderKinds = map[string]bool{"openprs": true, "pr": true, "activity": true, "pipelines": true, "build": true, "branch": true, "checkhead": true, "checks": true}

type statusReaderServingKey struct{}

// statusReaderServingContext marks reads a reader makes inside a read it
// serves as a whole (a Bitbucket head's checks); they are made at once,
// not queued behind the read they belong to.
func statusReaderServingContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, statusReaderServingKey{}, true)
}

func statusReaderServing(ctx context.Context) bool {
	serving, _ := ctx.Value(statusReaderServingKey{}).(bool)
	return serving
}

// statusReadTierFor is the priority of a background read of kind.
func statusReadTierFor(ctx context.Context, kind string) statusReadTier {
	switch {
	case statusSettling(ctx):
		return statusTierSettling
	case kind == "openprs":
		return statusTierOpenList
	case (kind == "build" || kind == "pipelines") && statusBuildReadFrom(ctx).age > statusForgeCacheAge():
		return statusTierIdleBase
	}
	return statusTierUnsettled
}

// statusReaderScope names the credential context of one cache entry, or
// reports that the entry has none other panes share.
func statusReaderScope(ctx context.Context, kind, forge, slug string) (string, bool) {
	entry := statusAuthEntry(ctx, kind, forge, slug)
	if !entry.known {
		return "", false
	}
	digest := sha256.Sum256([]byte("reader-scope-v1\x00" + entry.scope))
	return hex.EncodeToString(digest[:16]), true
}

// statusReaderFor is the queue and request for a background read of one
// cache entry, when the scheduled reader serves it: the shared strategy with
// a limited forge budget, and a credential context shared across panes.
func statusReaderFor(ctx context.Context, kind, forge, slug, key string) (*statusReaderQueue, statusReadRequest, bool) {
	if !statusReaderKinds[kind] || forge != "github.com" && forge != "bitbucket.org" || statusReaderServing(ctx) {
		return nil, statusReadRequest{}, false
	}
	if burst, _ := statusForgeAllowance(forge); burst >= 1<<30 || StatusForgeStrategy() == StatusForgeStrategyBatch {
		// Without a bucket there is nothing to schedule: each pane reads its
		// own PRs.
		return nil, statusReadRequest{}, false
	}
	if !statusAuthSelectionMatches(ctx, forge) {
		return nil, statusReadRequest{}, false
	}
	scope, ok := statusReaderScope(ctx, kind, forge, slug)
	if !ok {
		return nil, statusReadRequest{}, false
	}
	account := sha256.Sum256([]byte("reader-account-v1\x00" + forge + "\x00" + statusAuthForContext(ctx, forge).scope))
	queue := &statusReaderQueue{dir: filepath.Join(statusForgeCacheDir(), "reader-"+hex.EncodeToString(account[:12])), forge: forge}
	req := statusReadRequest{Version: 1, Kind: kind, Forge: forge, Slug: slug, Key: key, Tier: statusReadTierFor(ctx, kind), Scope: scope}
	req.id = statusReaderID(req)
	return queue, req, true
}

func statusReaderID(req statusReadRequest) string {
	digest := sha256.Sum256([]byte(req.Kind + "\x00" + req.Forge + "\x00" + req.Slug + "\x00" + req.Key + "\x00" + req.Scope))
	return hex.EncodeToString(digest[:16])
}

// statusReaderWait is how long a waiter waits for another pane's reader to
// answer: one and a half refill intervals, the refill a settling read waits
// for and half of one more for the read itself.
func statusReaderWait(forge string) time.Duration {
	every := statusGitHubEvery
	if forge == "bitbucket.org" {
		every = statusBitbucketEvery
	}
	return every + every/2
}

func (q *statusReaderQueue) path(prefix, id string) string {
	return filepath.Join(q.dir, prefix+id)
}

func (q *statusReaderQueue) ready() bool {
	return statusSecureCacheDir(statusForgeCacheDir()) && statusSecureCacheDir(q.dir)
}

// lock serializes changes to the queue's files; it is held only briefly.
func (q *statusReaderQueue) lock(ctx context.Context) (func(), error) {
	if !q.ready() {
		return nil, errors.New("scheduled reader queue")
	}
	return statusLockCacheContext(ctx, filepath.Join(q.dir, "queue"))
}

// statusReaderWriteFile publishes data at path atomically.
func statusReaderWriteFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func (q *statusReaderQueue) readRequest(path string) (statusReadRequest, bool) {
	raw, err := statusReaderReadFile(path)
	if err != nil {
		return statusReadRequest{}, false
	}
	var req statusReadRequest
	if json.Unmarshal(raw, &req) != nil || req.Version != 1 || req.Kind == "" || req.Scope == "" {
		return statusReadRequest{}, false
	}
	req.id = strings.TrimPrefix(filepath.Base(path), "q-")
	if req.id != statusReaderID(req) {
		return statusReadRequest{}, false
	}
	return req, true
}

// statusReaderReadFile reads a small regular file of the queue, never
// following a link.
func statusReaderReadFile(path string) ([]byte, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
		return nil, errors.New("scheduled reader file")
	}
	raw := make([]byte, info.Size())
	n, err := file.Read(raw)
	if err != nil && n == 0 {
		return nil, err
	}
	return raw[:n], nil
}

// register adds req to the queue, or joins the request already there: the
// queued request keeps its place, takes the higher of the two priorities,
// and is now answered only by a read that begins after this ask. A request
// answered since asked is not queued again; register returns that answer.
func (q *statusReaderQueue) register(ctx context.Context, req *statusReadRequest, asked time.Time) (*statusReadAnswer, error) {
	unlock, err := q.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if answer, ok := q.readAnswer(req.id); ok && answer.At >= asked.UnixNano() {
		return &answer, nil
	}
	path := q.path("q-", req.id)
	req.Asked = asked.UnixNano()
	req.Registered = req.Asked
	if queued, ok := q.readRequest(path); ok && queued.Expires > asked.UnixNano() {
		req.Registered = queued.Registered
		req.Tier = min(req.Tier, queued.Tier)
		req.Asked = max(req.Asked, queued.Asked)
	} else if q.count() >= statusReaderMaxQueued {
		// A full queue may be full of expired or unreadable requests that no
		// leader has swept, because a full queue admits no new waiter to lead.
		if queued, err := q.sweep(asked); err != nil || len(queued) >= statusReaderMaxQueued {
			return nil, errReaderQueueFull
		}
	}
	req.Expires = asked.Add(statusOpenListAge(req.Forge)).UnixNano()
	raw, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	return nil, statusReaderWriteFile(path, raw)
}

func (q *statusReaderQueue) count() int {
	entries, err := os.ReadDir(q.dir)
	if err != nil {
		return 0
	}
	count := 0
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "q-") {
			count++
		}
	}
	return count
}

// pending lists the queue in serving order, removing what has expired: old
// requests and answers, unreadable files and leftovers of interrupted writes.
func (q *statusReaderQueue) pending(ctx context.Context) ([]statusReadRequest, error) {
	unlock, err := q.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	queued, err := q.sweep(time.Now())
	if err != nil {
		return nil, err
	}
	sort.Slice(queued, func(i, j int) bool {
		a, b := queued[i], queued[j]
		if a.Tier != b.Tier {
			return a.Tier < b.Tier
		}
		if a.Registered != b.Registered {
			return a.Registered < b.Registered
		}
		return a.id < b.id
	})
	return queued, nil
}

// sweep removes what has expired by now and returns the live requests, in
// no order. The caller holds the queue lock.
func (q *statusReaderQueue) sweep(now time.Time) ([]statusReadRequest, error) {
	entries, err := os.ReadDir(q.dir)
	if err != nil {
		return nil, err
	}
	var queued []statusReadRequest
	for _, entry := range entries {
		name := entry.Name()
		path := filepath.Join(q.dir, name)
		switch {
		case strings.HasPrefix(name, "q-"):
			req, ok := q.readRequest(path)
			if !ok || req.Expires <= now.UnixNano() {
				_ = os.Remove(path)
				continue
			}
			queued = append(queued, req)
		case strings.HasPrefix(name, "a-"), strings.HasPrefix(name, ".tmp-"):
			if info, err := entry.Info(); err == nil && now.Sub(info.ModTime()) > statusReaderAnswerAge {
				_ = os.Remove(path)
			}
		}
	}
	return queued, nil
}

// answer records how the reader served req and takes it off the queue.
func (q *statusReaderQueue) answer(ctx context.Context, req statusReadRequest, answer statusReadAnswer) {
	answer.At = time.Now().UnixNano()
	if unlock, err := q.lock(ctx); err == nil {
		if raw, err := json.Marshal(answer); err == nil {
			_ = statusReaderWriteFile(q.path("a-", req.id), raw)
		}
		_ = os.Remove(q.path("q-", req.id))
		unlock()
	}
}

func (q *statusReaderQueue) readAnswer(id string) (statusReadAnswer, bool) {
	raw, err := statusReaderReadFile(q.path("a-", id))
	if err != nil {
		return statusReadAnswer{}, false
	}
	var answer statusReadAnswer
	if json.Unmarshal(raw, &answer) != nil || answer.At == 0 {
		return statusReadAnswer{}, false
	}
	return answer, true
}

// statusTryLock takes path's lock only if no other holder has it.
func statusTryLock(path string) (func(), bool) {
	fd, err := unix.Open(path, unix.O_CREAT|unix.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0600)
	if err != nil {
		return nil, false
	}
	file := os.NewFile(uintptr(fd), path)
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		file.Close()
		return nil, false
	}
	if unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB) != nil {
		file.Close()
		return nil, false
	}
	return func() { _ = unix.Flock(fd, unix.LOCK_UN); _ = file.Close() }, true
}

// tryLead takes the queue's leadership if no other reader holds it. The lock
// is released when its holder exits, however it exits.
func (q *statusReaderQueue) tryLead() (func(), bool) {
	if !q.ready() {
		return nil, false
	}
	return statusTryLock(filepath.Join(q.dir, "leader.lock"))
}

// statusReaderLocal is a waiter in this process, with the fetch its caller
// would have made. The reader uses it for the request instead of an executor.
type statusReaderLocal struct {
	fetch  func() ([]byte, error)
	done   chan struct{}
	once   sync.Once
	result statusReaderResult
}

func (l *statusReaderLocal) finish(result statusReaderResult) {
	l.once.Do(func() {
		l.result = result
		close(l.done)
	})
}

var statusReaderLocals = struct {
	sync.Mutex
	byID map[string][]*statusReaderLocal
}{byID: map[string][]*statusReaderLocal{}}

func (q *statusReaderQueue) localKey(id string) string { return q.dir + "\x00" + id }

func (q *statusReaderQueue) addLocal(id string, fetch func() ([]byte, error)) (*statusReaderLocal, func()) {
	local := &statusReaderLocal{fetch: fetch, done: make(chan struct{})}
	key := q.localKey(id)
	statusReaderLocals.Lock()
	statusReaderLocals.byID[key] = append(statusReaderLocals.byID[key], local)
	statusReaderLocals.Unlock()
	return local, func() {
		statusReaderLocals.Lock()
		defer statusReaderLocals.Unlock()
		waiting := statusReaderLocals.byID[key]
		for i, other := range waiting {
			if other == local {
				waiting = append(waiting[:i], waiting[i+1:]...)
				break
			}
		}
		if len(waiting) == 0 {
			delete(statusReaderLocals.byID, key)
		} else {
			statusReaderLocals.byID[key] = waiting
		}
	}
}

func (q *statusReaderQueue) locals(id string) []*statusReaderLocal {
	statusReaderLocals.Lock()
	defer statusReaderLocals.Unlock()
	return append([]*statusReaderLocal(nil), statusReaderLocals.byID[q.localKey(id)]...)
}

// statusReaderAwait registers req and waits for its answer. While no other
// pane serves the queue, the caller serves it, its own request included.
// fetch reads req as the caller would; the reader uses it when it serves req
// in this process. A waiter gives up after wait, and the request stays
// queued for the next reader. Its result is never an unaccounted read: a
// queue that cannot be used fails closed, as a spent budget.
func statusReaderAwait(ctx context.Context, q *statusReaderQueue, req statusReadRequest, fetch func() ([]byte, error), wait time.Duration) statusReaderResult {
	profile := statusProfileFrom(ctx)
	asked := time.Now()
	if err := ctx.Err(); err != nil {
		return statusReaderResult{refused: statusRefusalFor(err), err: err}
	}
	answer, err := q.register(ctx, &req, asked)
	if err != nil {
		if ctx.Err() != nil {
			return statusReaderResult{refused: statusRefusalFor(ctx.Err()), err: ctx.Err()}
		}
		profile.admission(errForgeBudget)
		return statusReaderDeferred(q.forge, statusRefusal{})
	}
	if answer != nil {
		return statusReaderAnswered(ctx, *answer)
	}
	local, remove := q.addLocal(req.id, fetch)
	defer remove()
	var waited time.Duration
	defer func() {
		if waited > 0 {
			profile.waitedReader(waited)
		}
	}()
	tick := statusReaderPoll
	pause := func(ctx context.Context) error {
		timer := time.NewTimer(tick) //nolint:forbidigo // The pause between retry.Poll attempts; a local answer ends it early.
		defer timer.Stop()
		started := time.Now()
		defer func() { waited += time.Since(started) }()
		tick = min(2*tick, statusReaderPollMax)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-local.done:
			return nil
		case <-timer.C:
			return nil
		}
	}
	answered := func() (statusReaderResult, bool) {
		select {
		case <-local.done:
			return statusReaderLocalResult(ctx, local.result), true
		default:
		}
		if answer, ok := q.readAnswer(req.id); ok && answer.At >= asked.UnixNano() {
			return statusReaderAnswered(ctx, answer), true
		}
		return statusReaderResult{}, false
	}
	var result statusReaderResult
	// Each attempt reads the answer, or takes the leader lock and serves a
	// term of the queue, which reads and publishes for any pane. An attempt
	// that does not end the wait leaves this request queued to be retried.
	err = retry.Poll(ctx, retry.Policy{Within: wait, Pause: pause}, func(ctx context.Context) (bool, error) {
		var ok bool
		if result, ok = answered(); ok {
			return true, nil
		}
		release, lead := q.tryLead()
		if !lead {
			return false, nil
		}
		stopped := q.lead(ctx)
		release()
		if result, ok = answered(); ok {
			return true, nil
		}
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if stopped.reason == "" {
			// The term ended without a refusal, yet this request is not
			// answered: its entry is being read or held elsewhere, or the
			// term ran out of time or reads, or the queue could not be
			// listed. Waiting goes on, as a pane's own read would wait.
			return false, nil
		}
		profile.queued()
		result = statusReaderDeferred(q.forge, stopped)
		return true, nil
	})
	switch {
	case err == nil:
		return result
	case errors.Is(err, retry.ErrExhausted):
		profile.queued()
		return statusReaderDeferred(q.forge, statusRefusal{})
	}
	return statusReaderResult{refused: statusRefusalFor(err), err: err}
}

// statusReaderDeferred is a request left queued: deferred by the shared
// budget unless the reader stopped for another reason, such as a cooldown.
func statusReaderDeferred(forge string, stopped statusRefusal) statusReaderResult {
	if stopped.reason == "" {
		_, every := statusForgeAllowance(forge)
		stopped = statusRefusal{reason: "shared-budget", retry: statusForgeNow().Add(every)}
	}
	cause := errForgeBudget
	if stopped.reason == "provider-cooldown" {
		cause = errForgeCooling
	}
	return statusReaderResult{refused: stopped, err: &statusAdmissionError{cause: cause, retry: stopped.retry}}
}

func statusReaderLocalResult(ctx context.Context, result statusReaderResult) statusReaderResult {
	if result.served && !result.own {
		statusProfileFrom(ctx).scheduled()
	}
	return result
}

func statusReaderAnswered(ctx context.Context, answer statusReadAnswer) statusReaderResult {
	if answer.OK {
		statusProfileFrom(ctx).scheduled()
		return statusReaderResult{served: true}
	}
	return statusReaderResult{served: true, err: &statusReaderError{reason: answer.Reason}}
}

// statusReaderTermState is what one term of leadership learned: requests it
// cannot serve now, requests to read on their own rather than in a batch,
// and the cap on batch size for the rest of the term: half the size of the
// last batch the forge refused as too long or malformed (HTTP 414 or 400),
// so a refused batch of three leaves single reads.
type statusReaderTermState struct {
	skipped, nobatch map[string]bool
	batchMax         int
}

// lead serves the queue for one term: requests in priority order until the
// queue is empty, the head cannot be admitted, or the term ends. It returns
// why it stopped when the head could not be admitted.
func (q *statusReaderQueue) lead(ctx context.Context) statusRefusal {
	end := time.Now().Add(statusReaderTerm)
	term := &statusReaderTermState{skipped: map[string]bool{}, nobatch: map[string]bool{}, batchMax: statusReaderBatchMax}
	for reads := 0; reads < statusReaderTermReads && time.Now().Before(end); {
		if err := ctx.Err(); err != nil {
			return statusRefusalFor(err)
		}
		queued, err := q.pending(ctx)
		if err != nil {
			return statusRefusal{}
		}
		head := q.next(queued, term)
		if head == nil {
			return statusRefusal{}
		}
		made, stopped, stop := q.serve(ctx, *head, queued, term)
		reads += made
		if stop {
			return stopped
		}
	}
	return statusRefusal{}
}

// next is the request to serve: within the highest tier this term has not
// passed over, the first request a pane of this process is waiting for,
// wherever it sits in that tier; when none is, the first of the tier. A pane
// waiting now is shown the answer now, while a request whose pane has
// exited is served once no request of its tier has a waiter here.
func (q *statusReaderQueue) next(queued []statusReadRequest, term *statusReaderTermState) *statusReadRequest {
	var head *statusReadRequest
	for i := range queued {
		if term.skipped[queued[i].id] {
			continue
		}
		if head != nil && queued[i].Tier != head.Tier {
			break
		}
		if len(q.locals(queued[i].id)) > 0 {
			return &queued[i]
		}
		if head == nil {
			head = &queued[i]
		}
	}
	return head
}

// serve reads the head request, or a batch it heads. It reports the reads
// it made, and stop with the refusal when the head was not admitted.
func (q *statusReaderQueue) serve(ctx context.Context, head statusReadRequest, queued []statusReadRequest, term *statusReaderTermState) (int, statusRefusal, bool) {
	// A request is read only in the credential context it was made in.
	if scope, ok := statusReaderScope(ctx, head.Kind, head.Forge, head.Slug); !ok || scope != head.Scope {
		term.skipped[head.id] = true
		return 0, statusRefusal{}, false
	}
	if batch := q.batchFor(ctx, head, queued, term); len(batch) > 1 {
		return q.serveBatch(ctx, batch, term)
	}
	if head.Kind == "checks" {
		return q.serveHeadChecks(ctx, head, term)
	}
	locals := q.locals(head.id)
	var fetch func() ([]byte, error)
	var after func([]byte, time.Time)
	if len(locals) > 0 {
		fetch = locals[0].fetch
	} else {
		fetch, after = statusReaderExecutor(ctx, head)
	}
	if fetch == nil {
		term.skipped[head.id] = true
		return 0, statusRefusal{}, false
	}
	// A held entry lock is a read of the same entry in flight elsewhere, or
	// a waiter holding it: the request stays queued, and this term passes it
	// over.
	unlock, ok := statusTryLock(statusForgeEntryPathContext(ctx, head.Kind, head.Forge, head.Slug, head.Key) + ".lock")
	if !ok {
		term.skipped[head.id] = true
		return 0, statusRefusal{}, false
	}
	defer unlock()
	if since, ok := statusForgeEntrySinceContext(ctx, head.Kind, head.Forge, head.Slug, head.Key); ok && since.UnixNano() >= head.Asked {
		// Another read that began after the newest ask already answered.
		q.finish(ctx, head, locals, statusReaderResult{served: true}, statusReadAnswer{OK: true})
		return 0, statusRefusal{}, false
	}
	admit := ctx
	if head.Tier <= statusTierSettling {
		admit = statusSettlingContext(ctx)
	}
	started := time.Now()
	raw, live, refused, err := statusWithForgeAdmissionContext(admit, StatusRefreshBackground, head.Forge, nil, fetch)
	if err != nil && (errors.Is(err, errForgeBudget) || errors.Is(err, errForgeCooling) || refused.reason != "" || ctx.Err() != nil) {
		// Not admitted, or the forge started cooling down: the request stays
		// queued, and nothing after it is admitted either.
		if refused.reason == "" {
			refused = statusRefusalFor(err)
		}
		return 0, refused, true
	}
	if len(locals) == 0 {
		statusProfileFrom(ctx).led()
	}
	if err != nil && len(locals) > 0 && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		// The waiter whose fetch this was gave up; the request is not answered,
		// and a later term reads it for whoever still asks.
		term.skipped[head.id] = true
		return 1, statusRefusal{}, false
	}
	if err != nil {
		reason := statusObservationFailure(err).Reason
		q.finish(ctx, head, locals, statusReaderResult{served: true, own: true, err: err}, statusReadAnswer{Reason: reason})
		return 1, statusRefusal{}, false
	}
	if live && !statusResourceWriteSince(ctx, head.Kind, head.Forge, head.Slug, head.Key, raw, started) {
		winner, ok := statusReadForgeEntryAnyContext(ctx, head.Kind, head.Forge, head.Slug, head.Key)
		if !ok {
			err := errors.New("superseding forge observation is unavailable")
			q.finish(ctx, head, locals, statusReaderResult{served: true, own: true, err: err}, statusReadAnswer{Reason: "refresh-failed"})
			return 1, statusRefusal{}, false
		}
		raw, live = winner, false
	} else if after != nil {
		after(raw, started)
	}
	q.finish(ctx, head, locals, statusReaderResult{served: true, own: true, raw: raw, live: live}, statusReadAnswer{OK: true})
	return 1, statusRefusal{}, false
}

// finish answers a request: its first local waiter, whose fetch was used,
// gets the read as its own; other local waiters and other panes read the
// shared cache.
func (q *statusReaderQueue) finish(ctx context.Context, req statusReadRequest, locals []*statusReaderLocal, own statusReaderResult, answer statusReadAnswer) {
	q.answer(ctx, req, answer)
	// The other waiters learn what the answer says: an answered read
	// (incomplete evidence included) is read from the cache, a failed one
	// carries its error.
	others := statusReaderResult{served: true}
	if !answer.OK {
		others.err = own.err
	}
	for i, local := range locals {
		if i == 0 && own.own {
			local.finish(own)
			continue
		}
		local.finish(others)
	}
}

// statusReaderShared is statusFetchSharedAdmissionContext through the
// scheduled reader: the read is published to the shared entry by whichever
// pane serves the queue. A request still queued when the wait ends serves
// the older bytes, deferred with the reason.
func statusReaderShared(ctx context.Context, q *statusReaderQueue, req statusReadRequest, stale []byte, fetch func() ([]byte, error)) ([]byte, bool, statusRefusal, error) {
	result := statusReaderAwait(ctx, q, req, fetch, statusReaderWait(req.Forge))
	// A caller cancelled while its read was published learns of the
	// cancellation, as after a read of its own; what was published stands.
	if err := ctx.Err(); err != nil {
		if result.own {
			return result.raw, result.live, statusRefusalFor(err), err
		}
		return nil, false, statusRefusalFor(err), err
	}
	switch {
	case result.served && result.err != nil:
		return nil, false, statusRefusal{}, result.err
	case result.own:
		return result.raw, result.live, statusRefusal{}, nil
	case result.served:
		if data, ok := statusReadForgeEntryAnyContext(ctx, req.Kind, req.Forge, req.Slug, req.Key); ok {
			return data, false, statusRefusal{}, nil
		}
		return nil, false, statusRefusal{}, errors.New("scheduled observation is unavailable")
	}
	if err := ctx.Err(); err != nil {
		return nil, false, statusRefusalFor(err), err
	}
	if len(stale) > 0 {
		return stale, false, result.refused, nil
	}
	return nil, false, result.refused, result.err
}
