package taba

import (
	"fmt"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// Provider options a project default may leave out. Each collection resolves
// them to its own stable value: a per-collection devtunnel name, and the
// service's local port for Tailscale Serve, which differs between collections
// for port_env targets. An explicit option always wins. The resolved value
// is part of the definition digest: when it changes, the change needs renewed
// approval and cleanup of the old registration like any other definition change.
const (
	tunnelDerivedListenerPort = "listener_port"
	tunnelDerivedRegistration = "registration"
)

// devTunnelDerivedHash is the length of the hex suffix that keeps derived
// registration names unique per collection and tunnel entry.
const devTunnelDerivedHash = 8

// tunnelLocalUser names the local user in derived registration names. Tests
// replace it.
var tunnelLocalUser = func() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	for _, name := range []string{"USER", "LOGNAME", "USERNAME"} {
		if v := os.Getenv(name); v != "" {
			return v
		}
	}
	return ""
}

// resolveDerivedTunnelOptions fills the options the effective policy omitted.
// local is the resolved loopback target of the service.
func (c *Context) resolveDerivedTunnelOptions(d *tunnelDefinition, local *url.URL) error {
	e := &d.Entry
	e.Derived = nil
	switch {
	case e.Policy.Provider == "tailscale" && e.Policy.Options.ListenerPort == 0:
		// Mirror the service's local port. A port_env target uses the
		// collection's own port, which collections allocate once and keep,
		// so two collections never share a listener. A literal x-wtc.url
		// port is the same in every collection.
		port, err := strconv.Atoi(local.Port())
		if err != nil || port < 1 || port > 65535 {
			return fmt.Errorf("Tailscale Serve listener port cannot be derived: the service target has no explicit port; set options.listener_port")
		}
		e.Policy.Options.ListenerPort = port
		e.Derived = append(e.Derived, tunnelDerivedListenerPort)
	case e.Policy.Provider == "devtunnel" && e.Policy.Mode == "persistent" && e.Policy.Options.Registration == "":
		if name, derive := c.devTunnelRegistrationFor(d.Owner, e.Key, e.Policy); derive {
			e.Policy.Options.Registration = name
			e.Derived = append(e.Derived, tunnelDerivedRegistration)
		}
	}
	return nil
}

// devTunnelRegistrationFor names a persistent devtunnel whose policy omits
// the registration. While a registration is retained its recorded name is
// kept, so a later change to the derivation inputs or rules never moves a
// live URL:
//   - a derived name is reused;
//   - a registration made before names were derived has no recorded name.
//     While its written policy is unchanged it keeps that definition, so an
//     upgrade is not a definition change. derive is then false.
//
// Otherwise the name is derived afresh.
func (c *Context) devTunnelRegistrationFor(owner string, key tunnelKey, policy tunnelPolicyEntry) (name string, derive bool) {
	if state, err := c.readTunnelJournal(); err == nil {
		if old := lifecycleEntry(&state, key); old != nil && old.needsCleanup() && old.Operation != nil && old.Operation.Lifecycle != nil {
			recorded := old.Operation.Lifecycle.Definition.Entry
			if recorded.Policy.Provider == "devtunnel" && recorded.Policy.Mode == "persistent" {
				if slices.Contains(recorded.Derived, tunnelDerivedRegistration) && devTunnelID(recorded.Policy.Options.Registration) {
					return recorded.Policy.Options.Registration, true
				}
				written := recorded.declaredPolicy()
				written.Enabled, policy.Enabled = nil, nil
				if recorded.Policy.Options.Registration == "" && len(recorded.Derived) == 0 && reflect.DeepEqual(written, policy) {
					return "", false
				}
			}
		}
	}
	return derivedDevTunnelID(tunnelLocalUser(), filepath.Base(c.Collection), owner, key), true
}

// derivedDevTunnelID is <user>-<collection>-<service>-<hash>: readable,
// lowercase letters, digits and single hyphens, at most 60 characters. The
// hash covers the local user name, the collection's tunnel owner and the full
// entry key, so two collections with the same name, two repositories with the
// same service and two entries for one service still get distinct names.
func derivedDevTunnelID(username, collection, owner string, key tunnelKey) string {
	parts := []string{}
	for _, part := range []string{username, collection, key.Service} {
		if slug := tunnelSlugPart(part); slug != "" {
			parts = append(parts, slug)
		}
	}
	readable := strings.Join(parts, "-")
	if limit := 60 - 1 - devTunnelDerivedHash; len(readable) > limit {
		readable = strings.TrimRight(readable[:limit], "-")
	}
	if readable == "" {
		readable = "taba"
	}
	sum := tunnelDigest([]byte(username + "\x00" + owner + "\x00" + key.String()))[:devTunnelDerivedHash]
	return readable + "-" + sum
}

func tunnelSlugPart(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.TrimRight(b.String(), "-")
}

// declaredPolicy is the entry's policy as written, without resolved options.
func (e tunnelEffectiveEntry) declaredPolicy() tunnelPolicyEntry {
	p := e.Policy
	for _, option := range e.Derived {
		switch option {
		case tunnelDerivedListenerPort:
			p.Options.ListenerPort = 0
		case tunnelDerivedRegistration:
			p.Options.Registration = ""
		}
	}
	return p
}
