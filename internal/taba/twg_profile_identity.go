package taba

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"taba.sh/taba/internal/forgecli"
)

// TWG profile identity (#610).
//
// A Bitbucket read through twg without TWG_BBC_TOKEN in the environment uses
// the Bitbucket login of a twg profile. `twg auth profile list` reports every
// saved profile's identity (name, account, site, environment, auth method and
// whether it holds a Bitbucket login) and, in TWG 1.4.8, no credential.
// Status resolves the profile twg would select for a Bitbucket command from
// that list and the environment, following twg's selection as modelled on
// TWG 1.4.8, and keys shared observations by that identity, the way a
// GitHub CLI keychain login is keyed by the account its hosts file names
// (#562). Whenever the selection cannot be established locally and
// unambiguously, status refuses the profile instead of sharing its reads.

// twgProfileIdentity is the credential-free identity of one twg profile
// login, plus the configuration that selected it.
type twgProfileIdentity struct {
	configDir, home, storage            string
	environment, id, name, user, userID string
	site, domain, cloudID, authMethod   string
	// Environment that changes which profile or Bitbucket user twg uses.
	bbcUser, siteSelector string
}

// values is the identity as digest input. Account and names compare
// case-insensitively (modelled on TWG 1.4.8).
func (p twgProfileIdentity) values() []string {
	return []string{p.configDir, p.home, p.storage, p.environment, p.id, strings.ToLower(p.name), strings.ToLower(p.user), p.userID,
		strings.ToLower(p.site), strings.ToLower(p.domain), strings.ToLower(p.cloudID), p.authMethod, p.bbcUser, p.siteSelector}
}

// twgProfileCatalog is the reply of `twg auth profile list --output json`
// (modelled on TWG 1.4.8, API version v2; a reply of another shape is
// refused, never guessed at).
type twgProfileCatalog struct {
	APIVersion string `json:"apiVersion"`
	Command    string `json:"command"`
	Data       *struct {
		ActiveEnvironment string            `json:"activeEnvironment"`
		Defaults          map[string]string `json:"defaults"`
		Profiles          []twgProfileEntry `json:"profiles"`
		Storage           string            `json:"storage"`
	} `json:"data"`
}

type twgProfileEntry struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	User        string `json:"user"`
	UserID      string `json:"userId"`
	Site        string `json:"site"`
	Domain      string `json:"domain"`
	CloudID     string `json:"cloudId"`
	OrgID       string `json:"orgId"`
	OrgDefault  bool   `json:"orgDefault"`
	Environment string `json:"environment"`
	AuthMethod  string `json:"authMethod"`
	Bitbucket   *bool  `json:"bitbucket"`
	Sites       []struct {
		Site    string `json:"site"`
		CloudID string `json:"cloudId"`
	} `json:"sites"`
	MappingCheck struct {
		Status string `json:"status"`
	} `json:"mappingCheck"`
}

// Value-free reasons a twg profile cannot be identified.
const (
	twgProfileNoTWG          = "twg is not installed"
	twgProfileProbeFailed    = "twg auth profile list failed"
	twgProfileProbeTimeout   = "twg auth profile list timed out"
	twgProfileUnrecognized   = "twg auth profile list gave an unrecognized reply"
	twgProfileNoDefault      = "no default twg profile is saved for the active environment"
	twgProfileNamedMissing   = "TWG_PROFILE names no saved twg profile"
	twgProfileSiteUnresolved = "TWG_SITE does not select exactly one saved twg profile locally; set TWG_PROFILE as well"
	twgProfileNoBitbucket    = "the selected twg profile has no Bitbucket login"
	twgProfileRetired        = "twg refuses the selected profile because its organization mapping is no longer valid; find its name with twg auth profile list, remove it with twg logout --profile <name> and log in again"
	twgProfileReplaced       = "TWG_OUTBOUND_AUTH or TWG_AUTH_DISABLED replaces the twg profile login"
)

// twgProfileError is why a twg profile login could not be identified. Its
// reason is one of the constants above.
type twgProfileError struct {
	reason    string
	transient bool // a failed or interrupted probe, not an answer
}

func (e *twgProfileError) Error() string { return e.reason }

// twgProfileReason is err's value-free reason.
func twgProfileReason(err error) string {
	var profile *twgProfileError
	if errors.As(err, &profile) {
		return profile.reason
	}
	return twgProfileProbeFailed
}

// twgProfileProbeTimeoutAfter bounds one `twg auth profile list`.
var twgProfileProbeTimeoutAfter = 5 * time.Second

// twgProfileCacheTTL bounds how long a process reuses an answer while the
// environment, the twg executable and twg's profile files are unchanged.
var twgProfileCacheTTL = time.Minute

type twgProfileCacheEntry struct {
	at       time.Time
	identity twgProfileIdentity
	err      error
}

var twgProfileCache = struct {
	sync.Mutex
	entries map[string]twgProfileCacheEntry
}{entries: map[string]twgProfileCacheEntry{}}

// twgProfileProbe resolves an operation's twg profile once; concurrent and
// later readers of the operation share the answer. A caller whose context
// ended gets that context's error, which is not remembered: it is a
// cancellation or deadline, not an answer about the profile, so a later
// reader of the operation asks again.
type twgProfileProbe struct {
	mu       sync.Mutex
	done     bool
	identity twgProfileIdentity
	err      error
}

func (p *twgProfileProbe) resolve(ctx context.Context) (twgProfileIdentity, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.done {
		return p.identity, p.err
	}
	if err := ctx.Err(); err != nil {
		return twgProfileIdentity{}, err
	}
	identity, err := resolveTWGProfileIdentity(ctx, twgProfileProbeTimeoutAfter)
	if err != nil && ctx.Err() != nil {
		return twgProfileIdentity{}, ctx.Err()
	}
	p.identity, p.err, p.done = identity, err, true
	return identity, err
}

// twgConfigDir is the directory twg reads its login profiles from.
func twgConfigDir(home string) string {
	if dir := strings.TrimSpace(os.Getenv("TWG_CONFIG_DIR")); dir != "" {
		return dir
	}
	if dir := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); dir != "" {
		return filepath.Join(dir, "twg")
	}
	return filepath.Join(home, ".config", "twg")
}

// twgProfileStamp names what a cached answer is known to depend on: the
// environment twg selects with, the twg executable, and the files twg keeps
// its profiles in (modelled on TWG 1.4.8). A change it does not see is picked
// up when twgProfileCacheTTL expires. Values stay in this process's memory as
// a map key.
func twgProfileStamp(configDir, home string) (string, bool) {
	path, err := exec.LookPath("twg")
	if err != nil {
		return "", false
	}
	var b strings.Builder
	stat := func(name string) {
		b.WriteString(name)
		if info, err := os.Lstat(name); err == nil {
			fmt.Fprintf(&b, "\x00%d\x00%d\x00%v", info.Size(), info.ModTime().UnixNano(), info.Mode())
		}
		b.WriteByte(0)
	}
	for _, name := range []string{"TWG_CONFIG_DIR", "XDG_CONFIG_HOME", "HOME", "TWG_PROFILE", "TWG_SITE", "TWG_BBC_USER", "TWG_OUTBOUND_AUTH", "TWG_AUTH_DISABLED", "TWG_SECRET_STORE", "TWG_AUTH_STORAGE_KEY"} {
		value, set := os.LookupEnv(name)
		fmt.Fprintf(&b, "%s=%t:%s\x00", name, set, value)
	}
	stat(path)
	stat(configDir)
	for _, name := range []string{"auth.conf", "auth-profiles.json", "auth_oauth.conf", "auth_api.conf", "auth_oauth_stg.conf", "auth_api_stg.conf", "auth-storage", filepath.Join("auth-storage", "auth.db"), filepath.Join("auth-storage", "auth.db-wal")} {
		stat(filepath.Join(configDir, name))
	}
	stat(filepath.Join(home, ".twg"))
	stat(filepath.Join(home, ".twg", "auth.conf"))
	return b.String(), true
}

// resolveTWGProfileIdentity identifies the twg profile login a Bitbucket
// read through twg would use. Each probe is bounded by timeout; an answer
// (not a failed probe) is reused for twgProfileCacheTTL while nothing it
// depends on changed.
func resolveTWGProfileIdentity(ctx context.Context, timeout time.Duration) (twgProfileIdentity, error) {
	if twgTruthy(os.Getenv("TWG_OUTBOUND_AUTH")) || twgTruthy(os.Getenv("TWG_AUTH_DISABLED")) {
		return twgProfileIdentity{}, &twgProfileError{reason: twgProfileReplaced}
	}
	home, _ := os.UserHomeDir()
	configDir := twgConfigDir(home)
	stamp, ok := twgProfileStamp(configDir, home)
	if !ok {
		return twgProfileIdentity{}, &twgProfileError{reason: twgProfileNoTWG, transient: true}
	}
	twgProfileCache.Lock()
	cached, hit := twgProfileCache.entries[stamp]
	twgProfileCache.Unlock()
	if hit && time.Since(cached.at) < twgProfileCacheTTL {
		return cached.identity, cached.err
	}
	identity, err := probeTWGProfileIdentity(ctx, timeout, configDir, home)
	var profileErr *twgProfileError
	if err == nil || (errors.As(err, &profileErr) && !profileErr.transient) {
		twgProfileCache.Lock()
		for key, entry := range twgProfileCache.entries {
			if time.Since(entry.at) >= twgProfileCacheTTL {
				delete(twgProfileCache.entries, key)
			}
		}
		twgProfileCache.entries[stamp] = twgProfileCacheEntry{at: time.Now(), identity: identity, err: err}
		twgProfileCache.Unlock()
	}
	return identity, err
}

// twgTruthy reads a twg boolean switch: unset, empty and the usual false
// spellings are off.
func twgTruthy(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "0", "false", "no", "off":
		return false
	}
	return true
}

// twgProfileReplyLimit is the largest reply accepted; a larger one is
// treated as unrecognized after it was read.
const twgProfileReplyLimit = 1 << 20

// probeTWGProfileIdentity runs `twg auth profile list` once, under timeout,
// with the environment a read child gets. Its stderr is never kept.
func probeTWGProfileIdentity(ctx context.Context, timeout time.Duration, configDir, home string) (twgProfileIdentity, error) {
	child, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := forgecli.CommandContext(child, "twg", "auth", "profile", "list", "--output", "json", "--output-summary", "none")
	cmd.WaitDelay = 200 * time.Millisecond
	cmd.Env = append(os.Environ(), twgChildEnv()...)
	cmd.Stderr = &boundedBuffer{limit: 0}
	done := statusProfileForgeCall(statusProfileKind(ctx, statusCallAuth), "twg")
	out, err := cmd.Output()
	done(err)
	switch {
	case ctx.Err() != nil:
		return twgProfileIdentity{}, &twgProfileError{reason: twgProfileProbeFailed, transient: true}
	case child.Err() != nil:
		return twgProfileIdentity{}, &twgProfileError{reason: twgProfileProbeTimeout, transient: true}
	case errors.Is(err, exec.ErrNotFound):
		return twgProfileIdentity{}, &twgProfileError{reason: twgProfileNoTWG, transient: true}
	case err != nil:
		return twgProfileIdentity{}, &twgProfileError{reason: twgProfileProbeFailed, transient: true}
	case len(out) > twgProfileReplyLimit:
		return twgProfileIdentity{}, &twgProfileError{reason: twgProfileUnrecognized}
	}
	var catalog twgProfileCatalog
	if json.Unmarshal(out, &catalog) != nil {
		return twgProfileIdentity{}, &twgProfileError{reason: twgProfileUnrecognized}
	}
	entry, environment, err := selectTWGProfile(catalog, os.Getenv("TWG_PROFILE"), os.Getenv("TWG_SITE"))
	if err != nil {
		return twgProfileIdentity{}, err
	}
	return twgProfileIdentity{
		configDir: configDir, home: home, storage: catalog.Data.Storage, environment: environment,
		id: entry.ID, name: entry.Name, user: entry.User, userID: entry.UserID,
		site: entry.Site, domain: entry.Domain, cloudID: entry.CloudID, authMethod: entry.AuthMethod,
		bbcUser: os.Getenv("TWG_BBC_USER"), siteSelector: strings.TrimSpace(os.Getenv("TWG_SITE")),
	}, nil
}

// selectTWGProfile picks the profile twg selects for a Bitbucket command
// (modelled on TWG 1.4.8):
// TWG_PROFILE by name ("default" for the saved default), otherwise TWG_SITE
// routed among saved profiles, otherwise the active environment's default.
// The profile must hold a Bitbucket login. Every ambiguity refuses.
func selectTWGProfile(catalog twgProfileCatalog, profile, site string) (twgProfileEntry, string, error) {
	unrecognized := &twgProfileError{reason: twgProfileUnrecognized}
	if catalog.APIVersion != "v2" || catalog.Command != "auth.profile.list" || catalog.Data == nil {
		return twgProfileEntry{}, "", unrecognized
	}
	data := catalog.Data
	seenID, seenName := map[string]bool{}, map[string]bool{}
	for _, entry := range data.Profiles {
		name := strings.ToLower(entry.Name)
		if entry.ID == "" || name == "" || entry.Environment == "" || entry.Bitbucket == nil || seenID[entry.ID] || seenName[name] {
			return twgProfileEntry{}, "", unrecognized
		}
		seenID[entry.ID], seenName[name] = true, true
	}
	active := data.ActiveEnvironment
	if active == "" {
		active = "prod"
	}
	byID := func(id string) (twgProfileEntry, bool) {
		for _, entry := range data.Profiles {
			if id != "" && entry.ID == id {
				return entry, true
			}
		}
		return twgProfileEntry{}, false
	}
	profile, site = strings.TrimSpace(profile), strings.TrimSpace(site)
	var selected twgProfileEntry
	var found bool
	switch {
	case profile != "" && !strings.EqualFold(profile, "default"):
		for _, entry := range data.Profiles {
			if strings.EqualFold(entry.Name, profile) {
				selected, found = entry, true
			}
		}
		if !found {
			return twgProfileEntry{}, "", &twgProfileError{reason: twgProfileNamedMissing}
		}
	case profile == "" && site != "":
		selected, found = selectTWGProfileBySite(data.Profiles, data.Defaults, site)
		if !found {
			return twgProfileEntry{}, "", &twgProfileError{reason: twgProfileSiteUnresolved}
		}
	default:
		if selected, found = byID(data.Defaults[active]); !found {
			return twgProfileEntry{}, "", &twgProfileError{reason: twgProfileNoDefault}
		}
	}
	if selected.MappingCheck.Status == "deletion_pending" {
		return twgProfileEntry{}, "", &twgProfileError{reason: twgProfileRetired}
	}
	if !*selected.Bitbucket {
		return twgProfileEntry{}, "", &twgProfileError{reason: twgProfileNoBitbucket}
	}
	return selected, selected.Environment, nil
}

// twgSitePrefix is a bare Atlassian site prefix (modelled on TWG 1.4.8).
var twgSitePrefix = regexp.MustCompile(`(?i)^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$`)

// twgCloudID is a bare cloud id.
var twgCloudID = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func selectTWGProfileBySite(profiles []twgProfileEntry, defaults map[string]string, site string) (twgProfileEntry, bool) {
	var hosts []string
	cloudID := ""
	switch {
	case twgCloudID.MatchString(site):
		cloudID = strings.ToLower(site)
	case twgSitePrefix.MatchString(site):
		prefix := strings.ToLower(site)
		hosts = []string{prefix + ".atlassian.net", prefix + ".jira.com", prefix + ".jira-dev.com"}
	default:
		raw := site
		if !strings.Contains(raw, "://") {
			raw = "https://" + raw
		}
		parsed, err := url.Parse(raw)
		if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.Port() != "" || (parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.Fragment != "" {
			return twgProfileEntry{}, false
		}
		hosts = []string{strings.ToLower(parsed.Hostname())}
	}
	matches := func(entry twgProfileEntry) bool {
		if cloudID != "" {
			if strings.EqualFold(entry.CloudID, cloudID) {
				return true
			}
			for _, s := range entry.Sites {
				if strings.EqualFold(s.CloudID, cloudID) {
					return true
				}
			}
			return false
		}
		names := []string{entry.Domain, entry.Site}
		for _, s := range entry.Sites {
			names = append(names, s.Site)
		}
		for _, name := range names {
			for _, host := range hosts {
				if name != "" && strings.EqualFold(name, host) {
					return true
				}
			}
		}
		return false
	}
	var candidates, oauth []twgProfileEntry
	environment, organization := "", ""
	for _, entry := range profiles {
		if !matches(entry) {
			continue
		}
		if environment != "" && entry.Environment != environment {
			return twgProfileEntry{}, false
		}
		environment = entry.Environment
		if entry.OrgID != "" {
			organization = entry.OrgID
		}
		candidates = append(candidates, entry)
		if entry.AuthMethod == "oauth" {
			oauth = append(oauth, entry)
		}
	}
	if organization != "" {
		routed, found := twgOrganizationProfile(profiles, environment, organization)
		if !found || len(candidates) != 1 || routed.ID != candidates[0].ID {
			return twgProfileEntry{}, false
		}
		return routed, true
	}
	for _, entry := range candidates {
		if entry.ID == defaults[environment] {
			return entry, true
		}
	}
	switch {
	case len(candidates) == 1:
		return candidates[0], true
	case len(oauth) == 1:
		return oauth[0], true
	}
	return twgProfileEntry{}, false
}

func twgOrganizationProfile(profiles []twgProfileEntry, environment, organization string) (twgProfileEntry, bool) {
	var members, oauth []twgProfileEntry
	for _, entry := range profiles {
		if entry.Environment != environment || entry.OrgID != organization || entry.MappingCheck.Status == "deletion_pending" {
			continue
		}
		if entry.OrgDefault {
			return entry, true
		}
		members = append(members, entry)
		if entry.AuthMethod == "oauth" {
			oauth = append(oauth, entry)
		}
	}
	switch {
	case len(members) == 1:
		return members[0], true
	case len(oauth) == 1:
		return oauth[0], true
	}
	return twgProfileEntry{}, false
}
