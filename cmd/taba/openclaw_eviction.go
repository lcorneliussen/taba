package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"taba.sh/taba/internal/gitref"
	"taba.sh/taba/internal/openclaw"
	"taba.sh/taba/internal/prompts"
	"taba.sh/taba/internal/taba"
)

// Recovery states of a missing gateway checkout (#327), as the gateway's own
// worktree records show them. Only RecoveryRestorable has something to
// restore; only the states nothing can restore allow a fresh worktree.
const (
	RecoveryRestorable          = "restorable"           // evicted, snapshot present
	RecoverySnapshotExpired     = "snapshot-expired"     // evicted, recorded snapshot no longer resolves
	RecoverySnapshotUnavailable = "snapshot-unavailable" // evicted, no snapshot recorded
	RecoveryNoRecord            = "no-record"            // the gateway lists no worktree at this path
	RecoveryUnknown             = "unknown"              // records unreadable, ambiguous or inconsistent
)

// missingCheckout is a repository of a gateway collection folder whose link
// points at a managed worktree that is gone, typically because the gateway's
// idle cleanup evicted it.
type missingCheckout struct {
	Repo string `json:"repo"`
	// Path is where the link points: the managed worktree that is missing.
	Path   string `json:"path"`
	Branch string `json:"branch"`
	// Recovery is one of the Recovery* states; WorktreeID is the native
	// worktree record's id when there is exactly one.
	Recovery   string `json:"recovery"`
	WorktreeID string `json:"worktreeId,omitempty"`
	Reason     string `json:"reason,omitempty"`
	// RemoteBranch is the pushed branch a fresh worktree would continue
	// from, when the gateway's clone has fetched it.
	RemoteBranch string `json:"remoteBranch,omitempty"`
	// Recover says what to do, in words for the agent and the person.
	Recover string `json:"recover"`
	remote  string
}

// nativeWorktree is one record of `openclaw worktrees list --json`: the same
// read the plugin's Collection card makes. Only the fields recovery needs.
type nativeWorktree struct {
	ID          string   `json:"id"`
	OwnerKind   string   `json:"ownerKind"`
	OwnerID     string   `json:"ownerId"`
	Path        string   `json:"path"`
	RepoRoot    string   `json:"repoRoot"`
	Branch      string   `json:"branch"`
	RemovedAt   *float64 `json:"removedAt"`
	SnapshotRef string   `json:"snapshotRef"`
}

// listNativeWorktrees runs the gateway host's read-only worktree listing.
// It never restores, removes or allocates; tests replace it.
var listNativeWorktrees = func() ([]byte, error) {
	if _, err := exec.LookPath("openclaw"); err != nil {
		return nil, errNoOpenClaw
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "openclaw", "worktrees", "list", "--json").Output()
}

// nativeRecords reads the listing at most once for the caller.
type nativeRecords func() ([]nativeWorktree, error)

func onceNativeRecords() nativeRecords {
	var (
		done    bool
		records []nativeWorktree
		err     error
	)
	return func() ([]nativeWorktree, error) {
		if !done {
			records, err = nativeWorktreeRecords()
			done = true
		}
		return records, err
	}
}

func nativeWorktreeRecords() ([]nativeWorktree, error) {
	out, err := listNativeWorktrees()
	if err != nil {
		return nil, err
	}
	var doc struct {
		Worktrees *[]nativeWorktree `json:"worktrees"`
	}
	if err := json.Unmarshal(out, &doc); err != nil || doc.Worktrees == nil {
		return nil, errors.New("unexpected worktree listing")
	}
	return *doc.Worktrees, nil
}

// snapshotResolves runs the same read-only check as the plugin's restore:
// whether the recorded snapshot still names a commit in its repository.
// A check that cannot start leaves the decision to the native restore.
var snapshotResolves = func(repoRoot, ref string) bool {
	err := exec.Command("git", "-C", repoRoot, "rev-parse", "--verify", "--quiet", ref+"^{commit}").Run()
	var exit *exec.ExitError
	return err == nil || !errors.As(err, &exit)
}

// retainedMissingLinks are the registered repositories of the collection
// folder whose links point at a missing checkout, with each link's target.
// Links that escape the state directory, loop, or point at something other
// than a directory are observation errors: nothing about them can be said.
func retainedMissingLinks(stateDir, folder string) ([]missingCheckout, error) {
	c, err := taba.OpenCollection(folder)
	if err != nil {
		return nil, fmt.Errorf("cannot inspect retained collection links: %w", err)
	}
	var missing []missingCheckout
	for _, repo := range c.Registry.Repos {
		link := filepath.Join(folder, repo.Name)
		info, err := os.Lstat(link)
		if os.IsNotExist(err) {
			continue // No retained link: this check makes no ownership claim.
		}
		if err != nil {
			return nil, fmt.Errorf("cannot inspect retained repository link: %w", err)
		}
		if info.Mode()&os.ModeSymlink == 0 {
			continue
		}
		target, err := os.Readlink(link)
		if err != nil {
			return nil, fmt.Errorf("cannot inspect retained repository link: %w", err)
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(folder, target)
		}
		if err := plannerObservationWithin(stateDir, target); err != nil {
			return nil, err
		}
		checkout, err := os.Stat(link)
		if os.IsNotExist(err) {
			missing = append(missing, missingCheckout{Repo: repo.Name, Path: filepath.Clean(target), remote: repo.Remote})
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("cannot inspect retained checkout: %w", err)
		}
		if !checkout.IsDir() {
			return nil, errors.New("cannot inspect retained checkout: repository link does not point to a directory; ownership and recovery availability are unknown")
		}
	}
	return missing, nil
}

// missingGatewayCheckouts finds the collection's missing checkouts and says,
// as far as the gateway's records show, how each can be recovered. Reading
// them is read-only; a listing that cannot be read leaves recovery unknown.
func missingGatewayCheckouts(stateDir, folder, name string, read nativeRecords) ([]missingCheckout, error) {
	missing, err := retainedMissingLinks(stateDir, folder)
	if err != nil || len(missing) == 0 {
		return missing, err
	}
	records, listErr := read()
	ctx := gatewayPromptContext(name, nil)
	for i := range missing {
		classifyMissing(&missing[i], stateDir, name, records, listErr)
		missing[i].Recover = recoverAdvice(ctx, missing[i], name)
	}
	return missing, nil
}

func classifyMissing(m *missingCheckout, stateDir, name string, records []nativeWorktree, listErr error) {
	m.Branch = openclaw.Branch(name)
	repoRoot := ""
	switch {
	case listErr != nil:
		m.Recovery, m.Reason = RecoveryUnknown, "the gateway's worktree records could not be read here"
	default:
		var matches []nativeWorktree
		for _, r := range records {
			if r.Path != "" && filepath.Clean(r.Path) == m.Path {
				matches = append(matches, r)
			}
		}
		switch {
		case len(matches) == 0:
			m.Recovery, m.Reason = RecoveryNoRecord, "the gateway has no worktree record for it any more"
		case len(matches) > 1:
			m.Recovery, m.Reason = RecoveryUnknown, "several gateway worktree records name this path"
		default:
			r := matches[0]
			m.WorktreeID, repoRoot = r.ID, r.RepoRoot
			switch {
			case r.OwnerKind != "session" || (r.Branch != "" && r.Branch != m.Branch):
				m.Recovery, m.Reason = RecoveryUnknown, "its gateway worktree record belongs to another owner or branch"
			case r.RemovedAt == nil:
				m.Recovery, m.Reason = RecoveryUnknown, "its gateway worktree record says it was not evicted"
			case r.SnapshotRef == "":
				m.Recovery, m.Reason = RecoverySnapshotUnavailable, "it was evicted without a saved snapshot"
			case r.RepoRoot == "" || !snapshotResolves(r.RepoRoot, r.SnapshotRef):
				m.Recovery, m.Reason = RecoverySnapshotExpired, "its saved snapshot is no longer available"
			default:
				m.Recovery, m.Reason = RecoveryRestorable, "it was evicted and its snapshot is saved"
			}
		}
	}
	project := ""
	if repoRoot != "" {
		if info, err := os.Stat(repoRoot); err == nil && info.IsDir() {
			project = repoRoot
		}
	}
	if project == "" && m.remote != "" {
		project = openclaw.GatewayProjectDir(stateDir, openclaw.ParseOrigin(m.remote))
	}
	if project != "" && openclaw.HasRemoteBranch(project, m.Branch) {
		m.RemoteBranch = gitref.RemoteBranch("origin", m.Branch).Short()
	}
}

func recoverAdvice(ctx prompts.Context, m missingCheckout, name string) string {
	var text prompts.Text
	var err error
	switch m.Recovery {
	case RecoveryRestorable:
		text, err = prompts.Render(ctx, "openclaw.recovery-restore", map[string]string{"id": m.WorktreeID})
	case RecoveryUnknown:
		text, err = prompts.Render(ctx, "openclaw.recovery-unknown", nil)
	default:
		start := "no pushed " + m.Branch + " exists, so a fresh worktree starts from the base and work that was never pushed is not in it"
		if m.RemoteBranch != "" {
			start = "a fresh worktree continues from " + m.RemoteBranch
		}
		text, err = prompts.Render(ctx, "openclaw.recovery-replace", map[string]string{"start": start, "repo": m.Repo, "collection": name})
	}
	if err != nil {
		return "recovery guidance unavailable: " + err.Error()
	}
	return text.String()
}

// missingCheckoutsError explains missing checkouts as one error: what the
// gateway records show for each and how to recover it. what leads the
// message, naming what was refused and why.
func missingCheckoutsError(what string, missing []missingCheckout) error {
	sort.Slice(missing, func(i, j int) bool { return missing[i].Repo < missing[j].Repo })
	var b strings.Builder
	fmt.Fprintf(&b, "%s: the gateway removed checkouts of this collection, probably by idle eviction.", what)
	for _, m := range missing {
		fmt.Fprintf(&b, "\n  %s: missing checkout %s; recovery %s (%s", m.Repo, m.Path, m.Recovery, m.Reason)
		if m.WorktreeID != "" {
			fmt.Fprintf(&b, ", worktree %s", m.WorktreeID)
		}
		fmt.Fprintf(&b, "). To recover: %s.", m.Recover)
	}
	b.WriteString("\nDo not rerun add-repo with another name to repair the collection: that splits its branch.")
	return errors.New(b.String())
}

// refuseMissingGatewayCheckouts stops what needs every checkout of a gateway
// collection (starting, enlisting or provisioning its services, opening their
// tunnels, rendering) while some are missing, with what the gateway records
// show instead of a bare missing-path error. Elsewhere, or when the folder
// cannot be inspected, it says nothing and the command runs.
func refuseMissingGatewayCheckouts(collection, what string) error {
	if currentHost() != openclaw.HostOpenClaw || openclaw.GatewayFromEnv(os.Getenv) != nil {
		return nil
	}
	missing, err := missingGatewayCheckouts(gatewayStateDir(), collection, filepath.Base(collection), onceNativeRecords())
	if err != nil || len(missing) == 0 {
		return nil
	}
	return missingCheckoutsError(what, missing)
}

// gatewayCollectionFolders are the names of the gateway's collection folders,
// so that a collection all of whose worktrees were evicted still shows.
func gatewayCollectionFolders(stateDir string) []string {
	seen := map[string]bool{}
	dirs, _ := filepath.Glob(filepath.Join(stateDir, "wtc", "*", "*"))          // taba:allow-wtc: the gateway's folder name on disk
	legacy, _ := filepath.Glob(filepath.Join(stateDir, "wtc-collections", "*")) // taba:allow-wtc: older folders are still found
	for _, dir := range append(dirs, legacy...) {
		if info, err := os.Stat(dir); err == nil && info.IsDir() && openclaw.ValidWorktreeName(filepath.Base(dir)) {
			seen[filepath.Base(dir)] = true
		}
	}
	var names []string
	for name := range seen {
		names = append(names, name)
	}
	return names
}

// gateMissingCheckouts refuses a plan for a collection with missing
// checkouts: a restorable one is restored, not replaced, and one whose
// recovery is unknown is looked at first. Only with replaceMissing, the
// person's agreement, may checkouts nothing can restore be replaced.
func gateMissingCheckouts(missing []missingCheckout, replaceMissing bool) error {
	if len(missing) == 0 {
		if replaceMissing {
			return errors.New("--replace-missing replaces a missing checkout of an existing gateway collection, and this collection has none")
		}
		return nil
	}
	if !replaceMissing {
		return missingCheckoutsError("add-repo plans no new worktree", missing)
	}
	var blocking []missingCheckout
	for _, m := range missing {
		if m.Recovery == RecoveryRestorable || m.Recovery == RecoveryUnknown {
			blocking = append(blocking, m)
		}
	}
	if len(blocking) > 0 {
		return missingCheckoutsError("--replace-missing replaces only checkouts nothing can restore", blocking)
	}
	return nil
}

// missingFor is the missing checkout an add-repo request replaces: the link
// of the same repository when both remotes are known, else of that name.
func missingFor(missing []missingCheckout, repo, gitURL string) *missingCheckout {
	for i, m := range missing {
		if gitURL != "" && m.remote != "" {
			if openclaw.SameRepository(gitURL, m.remote) {
				return &missing[i]
			}
			continue
		}
		if m.Repo == repo {
			return &missing[i]
		}
	}
	return nil
}

// hasLiveWorktree reports whether one of the collection's managed worktrees
// is a checkout of the requested repository: a project of the gateway by
// name, or a repository by URL.
func hasLiveWorktree(worktrees []string, project, gitURL string) bool {
	if len(worktrees) == 0 {
		return false
	}
	origin := openclaw.Origin{Forge: openclaw.ForgeUnknown}
	if gitURL != "" {
		origin = openclaw.ParseOrigin(gitURL)
	} else if dir := openclaw.GatewayProjectDirByName(gatewayStateDir(), project); dir != "" {
		origin = openclaw.GatewayProjectOrigin(dir)
	}
	if origin.Forge == openclaw.ForgeUnknown {
		return false
	}
	for _, dir := range worktrees {
		if openclaw.CheckoutOfOrigin(dir, origin) {
			return true
		}
	}
	return false
}
