package taba

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// SetupDrift is what add-repo, new or catch-up would still change in this
// collection's own setup: secrets to link or refused, init hooks that did not
// complete, and generated skills, MCP configuration and toolchain cache that
// are out of date. Finding it reads and writes nothing.
type SetupDrift struct {
	Findings []string `json:"findings"`
	// Unchecked names the parts that could not be checked, and why.
	Unchecked []string `json:"unchecked,omitempty"`
}

func (c *Context) SetupDrift() SetupDrift {
	d := SetupDrift{Findings: []string{}}
	unchecked := func(part string, err error) {
		d.Unchecked = append(d.Unchecked, part+": "+err.Error())
	}
	secrets, err := c.LinkSecrets(SecretLinkOptions{DryRun: true})
	var refusal *SecretRefusalError
	if err != nil && !errors.As(err, &refusal) {
		unchecked("secrets", err)
	} else {
		var link []string
		for _, action := range secrets.Actions {
			if path, ok := strings.CutPrefix(action, "would link: "); ok {
				link = append(link, path)
			}
		}
		if len(link) > 0 {
			d.Findings = append(d.Findings, "secrets not linked: "+listSome(link))
		}
		if len(secrets.RefusedPaths) > 0 {
			d.Findings = append(d.Findings, "secrets refused (not gitignored): "+listSome(secrets.RefusedPaths))
		}
	}
	if init, err := c.incompleteInit(); err != nil {
		unchecked("init", err)
	} else if len(init) > 0 {
		d.Findings = append(d.Findings, "init hook not completed: "+listSome(init))
	}
	if skills, err := c.RenderSkills(SkillRenderOptions{DryRun: true}); err != nil {
		unchecked("skills", err)
	} else if changes := skillRenderChanges(skills.Actions); len(changes) > 0 {
		d.Findings = append(d.Findings, "skills render would change: "+listSome(changes))
	}
	if _, err := os.Stat(filepath.Join(c.Harness, ".mcp-servers.yml")); err == nil {
		outputs, err := c.RenderMCP()
		if err == nil {
			var changed []string
			if changed, err = c.WriteMCP(outputs, true); err == nil && len(changed) > 0 {
				d.Findings = append(d.Findings, "MCP render would change: "+listSome(changed))
			}
		}
		if err != nil {
			unchecked("mcp", err)
		}
	} else if !os.IsNotExist(err) {
		unchecked("mcp", err)
	}
	if current, err := c.toolchainCacheCurrent(); err != nil {
		unchecked("toolchain", err)
	} else if !current {
		d.Findings = append(d.Findings, "toolchain cache would refresh: .env.toolchain")
	}
	return d
}

// listSome joins the first few items and counts the rest.
func listSome(items []string) string {
	const shown = 5
	if len(items) <= shown {
		return strings.Join(items, ", ")
	}
	return strings.Join(items[:shown], ", ") + fmt.Sprintf(", +%d more", len(items)-shown)
}

// skillRenderChanges keeps the dry-run actions that would change a file.
// The toolchain cache is checked on its own: a dry run always lists it.
func skillRenderChanges(actions []string) []string {
	var out []string
	for _, action := range actions {
		if strings.HasPrefix(action, "skip ") || strings.HasPrefix(action, "scope:") || action == "would refresh: .env.toolchain" {
			continue
		}
		out = append(out, action)
	}
	return out
}

// toolchainCacheCurrent reports whether .env.toolchain exists for the current
// configuration and still names existing directories.
func (c *Context) toolchainCacheCurrent() (bool, error) {
	cache := filepath.Join(c.Collection, ".env.toolchain")
	if _, err := os.Stat(cache); os.IsNotExist(err) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	fingerprint, err := agentEnvConfigFingerprint(c.Harness)
	if err != nil {
		return false, err
	}
	if fingerprint, err = withLocalMiseOverride(fingerprint, c.Collection); err != nil {
		return false, err
	}
	if readToolchainCacheField(cache, "# Config-SHA256=") != fingerprint {
		return false, nil
	}
	// An empty path is a valid cache: the collection pins no tools.
	return readToolchainCache(cache) == "" || toolchainCacheFresh(c.Collection, cache), nil
}
