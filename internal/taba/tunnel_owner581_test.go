package taba

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A collection-scoped entry lives in <collection>/.config/tunnels.toml. The
// Tailscale reservation inventory walks the receiving project's folders; a
// plain folder there that happens to hold a harness/ directory, such as a
// control root with per-repository inputs, is not a collection and must not
// block start or reconcile (#581). Everything is synthetic: fake LocalAPI
// transport, synthetic socket, no provider executable.

func owner581ControlRoot(t *testing.T, c *Context) string {
	t.Helper()
	receiver, err := c.receivingContext()
	if err != nil || receiver.Project == nil {
		t.Fatal("receiver has no project", err)
	}
	root := filepath.Join(receiver.Project.Root, ".config")
	fixtureFile(t, filepath.Join(root, "harness", "synthetic.env"), "SYNTHETIC=1\n", 0600)
	if _, err := os.Stat(filepath.Join(c.Collection, ".config", "tunnels.toml")); err != nil {
		t.Fatal("entry is not collection-scoped:", err)
	}
	return root
}

func owner581Run(c *Context, p *tunnelProviderRuntime, action string) error {
	return c.runManagedTunnel(context.Background(), TunnelOptions{Service: "web", Name: "preview"}, action, p)
}

func TestTunnelOwner581CollectionEntryStartsBesideControlRootWithHarnessFolder(t *testing.T) {
	c, p, d := reservation482Receiver(t)
	root := owner581ControlRoot(t, c)
	// The project policy lock beside it is expected; its harness/ subfolder
	// is left unchanged.
	before := reservation482Tree(t, filepath.Join(root, "harness"))
	if err := owner581Run(c, p, "start"); err != nil {
		t.Fatal("collection-scoped tailnet entry did not start:", err)
	}
	if !reservation482Reserved(t, c) {
		t.Fatal("reservation receipt was not recorded")
	}
	if reservation482Tree(t, filepath.Join(root, "harness")) != before {
		t.Fatal("reservation inventory changed the folder")
	}
	served := false
	for _, call := range d.journal {
		served = served || call == "POST /localapi/v0/serve-config"
	}
	if !served {
		t.Fatal("start did not reach the synthetic daemon:", d.journal)
	}
}

func TestTunnelOwner581ReconcileRecoversPendingEntry(t *testing.T) {
	for _, state := range []string{".wtc", ".taba"} {
		t.Run(state, func(t *testing.T) {
			c, p, _ := reservation482Receiver(t)
			root := owner581ControlRoot(t, c)
			// Collection state in a non-collection folder is unverifiable
			// evidence: start still refuses, names the folder, and leaves the
			// entry pending exactly as in the report.
			if err := os.MkdirAll(filepath.Join(root, state), 0700); err != nil {
				t.Fatal(err)
			}
			err := owner581Run(c, p, "start")
			if err == nil || !strings.Contains(err.Error(), "tunnel reservation owner") || !strings.Contains(err.Error(), `".config"`) {
				t.Fatal("folder with collection state was not refused:", err)
			}
			if reservation482Reserved(t, c) {
				t.Fatal("refused reservation was recorded")
			}
			if err := os.RemoveAll(filepath.Join(root, state)); err != nil {
				t.Fatal(err)
			}
			if err := owner581Run(c, p, "reconcile"); err != nil {
				t.Fatal("reconcile did not recover the pending entry:", err)
			}
			if err := owner581Run(c, p, "start"); err != nil {
				t.Fatal("start after reconcile failed:", err)
			}
			if !reservation482Reserved(t, c) {
				t.Fatal("reservation receipt was not recorded")
			}
		})
	}
}
