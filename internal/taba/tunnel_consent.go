package taba

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

type tunnelDefinition struct {
	ControlScope       string               `json:"control_scope,omitempty"`
	Directory          string               `json:"directory,omitempty"`
	RepositoryIdentity string               `json:"repository_identity,omitempty"`
	Owner              string               `json:"owner"`
	Entry              tunnelEffectiveEntry `json:"entry"`
	Target             string               `json:"target"`
	ProviderScope      string               `json:"provider_scope"` // non-secret account/zone/cluster binding
	HooksDigest        string               `json:"hooks_digest"`
	ReloadDigest       string               `json:"reload_digest"`
}

func tunnelDigest(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func validTunnelDigest(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == sha256.Size && hex.EncodeToString(b) == s
}

func (d tunnelDefinition) digest() (string, error) {
	if d.ControlScope != "" && !validTunnelDigest(d.ControlScope) {
		return "", fmt.Errorf("invalid receiving tunnel scope binding")
	}
	if d.Directory != "" && (!runtimeTaskPath(d.Directory) || filepath.Base(d.Directory) != d.Directory) || d.RepositoryIdentity != "" && !validTunnelDigest(d.RepositoryIdentity) {
		return "", fmt.Errorf("invalid resolved tunnel repository identity")
	}
	if !tunnelComponent.MatchString(d.Owner) || d.ProviderScope == "" || len(d.ProviderScope) > 512 || strings.ContainsAny(d.ProviderScope, "\r\n\x00") || !d.Entry.Matched || d.Entry.Disabled || d.Entry.Policy.disabled() {
		return "", fmt.Errorf("tunnel definition needs owner, provider scope and a matched enabled entry")
	}
	if !filepath.IsAbs(d.Entry.Source) || (d.Entry.Scope != "project" && d.Entry.Scope != "collection") {
		return "", fmt.Errorf("tunnel definition needs explicit receiving policy provenance")
	}
	if err := d.Entry.Key.validate(); err != nil {
		return "", err
	}
	if err := d.Entry.Policy.validate(); err != nil {
		return "", err
	}
	// A definition carries concrete provider values; derived ones are resolved
	// before approval and recorded with their provenance.
	if d.Entry.Policy.Provider == "tailscale" && d.Entry.Policy.Options.ListenerPort == 0 {
		return "", fmt.Errorf("unresolved Tailscale Serve listener port")
	}
	for i, option := range d.Entry.Derived {
		tailscale := option == tunnelDerivedListenerPort && d.Entry.Policy.Provider == "tailscale"
		devtunnel := option == tunnelDerivedRegistration && d.Entry.Policy.Provider == "devtunnel" && d.Entry.Policy.Mode == "persistent"
		if !tailscale && !devtunnel || slices.Contains(d.Entry.Derived[:i], option) {
			return "", fmt.Errorf("invalid derived tunnel option")
		}
	}
	if _, err := parseTunnelAddress(d.Target); err != nil {
		return "", fmt.Errorf("invalid tunnel target URL")
	}
	for _, s := range []string{d.HooksDigest, d.ReloadDigest} {
		if s != "" && !validTunnelDigest(s) {
			return "", fmt.Errorf("invalid tunnel hook or reload digest")
		}
	}
	// Canonicalize enabled=true and absence to the same effective definition.
	d.Entry.Policy.Enabled = nil
	// Session selection changes without changing what was approved. Source,
	// provider inputs, callbacks and reload targets remain definition-bound.
	d.Entry.Selected = nil
	data, err := json.Marshal(d)
	if err != nil {
		return "", err
	}
	return tunnelDigest(data), nil
}

type tunnelConsent struct {
	Definition string `json:"definition"`
	// Public records approval of potentially public exposure, not an access
	// observation. Actual exposure and its evidence remain separate.
	Public bool `json:"public"`
}

// The caller must supply an observation taken for this definition at use time;
// this type does not track freshness. A declaration or provider name is not proof.
type tunnelAccessEvidence struct {
	Definition string
	Exposure   string
	Verified   bool
}

func (e tunnelAccessEvidence) private(digest string, desired string) bool {
	return e.Verified && e.Definition == digest && e.Exposure == desired && (e.Exposure == "tailnet" || e.Exposure == "account")
}

func newTunnelConsent(d tunnelDefinition, explicitPublic bool, evidence tunnelAccessEvidence) (tunnelConsent, error) {
	digest, err := d.digest()
	if err != nil {
		return tunnelConsent{}, err
	}
	// Without verified private access for this definition, every mode needs
	// approval for potentially public exposure, even a declared private mode.
	if !explicitPublic && !evidence.private(digest, d.Entry.Policy.Access) {
		return tunnelConsent{}, fmt.Errorf("explicit approval for potentially public exposure is required without verified private access")
	}
	return tunnelConsent{digest, explicitPublic}, nil
}

func (c tunnelConsent) permits(d tunnelDefinition, evidence tunnelAccessEvidence) bool {
	digest, err := d.digest()
	return err == nil && validTunnelDigest(c.Definition) && c.Definition == digest &&
		(c.Public || evidence.private(digest, d.Entry.Policy.Access))
}
