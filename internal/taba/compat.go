package taba

import (
	"os"
	"path/filepath"

	"taba.sh/taba/internal/envcompat"
)

// The compatibility switch for the old names (#375). During 0.2.x they keep
// working unless a project turns them off in the [compat] table of its harness
// taba.toml. A collection overrides its project with envcompat.SwitchName, in
// its environment or its .env.collection.local, so one collection can try the
// project without them first.

// WTCCompatSource says where the collection's setting comes from.
type WTCCompatSource string

const (
	WTCCompatDefault    WTCCompatSource = "default"
	WTCCompatHarness    WTCCompatSource = "harness taba.toml [compat] wtc" // taba:allow-wtc: compat switch, goes in 0.3
	WTCCompatLocal      WTCCompatSource = ".env.collection.local " + envcompat.SwitchName
	WTCCompatProcessEnv WTCCompatSource = "environment " + envcompat.SwitchName
)

// wtcCompatDefault is the setting for a project that says nothing. It flips
// to off in a later 0.2.x release; 0.3 removes the old names.
const wtcCompatDefault = true

// WTCCompat reports whether this collection keeps the old names working.
func (c *Context) WTCCompat() bool {
	on, _ := c.WTCCompatSetting()
	return on
}

// WTCCompatSetting returns the setting and where it comes from: the
// environment, then .env.collection.local, then the harness, then the default.
func (c *Context) WTCCompatSetting() (bool, WTCCompatSource) {
	if on, ok := envcompat.ParseSwitch(os.Getenv(envcompat.SwitchName)); ok {
		return on, WTCCompatProcessEnv
	}
	if c.Collection != "" {
		if data, err := os.ReadFile(filepath.Join(c.Collection, ".env.collection.local")); err == nil {
			if on, ok := envcompat.ParseSwitch(envcompat.Assignments(data)[envcompat.SwitchName]); ok {
				return on, WTCCompatLocal
			}
		}
	}
	if c.Config.Compat.Legacy != nil {
		return *c.Config.Compat.Legacy, WTCCompatHarness
	}
	return wtcCompatDefault, WTCCompatDefault
}

// BothNames renders a generated setting for this collection, such as the
// environment of a workspace opened from another collection.
func (c *Context) BothNames(legacyName, value string) []string { return c.bothNames(legacyName, value) }

// compatWord passes the setting to shell code.
func compatWord(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

// bothNames renders a generated setting under the names this collection reads.
func (c *Context) bothNames(legacyName, value string) []string {
	return envcompat.BothFor(c.WTCCompat(), legacyName, value)
}
