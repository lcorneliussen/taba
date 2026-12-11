package taba

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPromoteSummaryCountsEachOwnerOnce(t *testing.T) {
	root := t.TempDir()
	cache := filepath.Join(root, "cache")
	owner := func(name string) string { return filepath.Join(root, ".bare", name+".git") }
	p := &PromotePlan{Layout: PromoteParent, Root: root, Repos: []PromoteRepo{
		{Name: "api", Owner: owner("api"), From: filepath.Join(cache, "api.git"), Along: true},
		{Name: "db", Owner: owner("db"), From: filepath.Join(cache, "db.git")},
		{Name: "web", Owner: owner("web")},
		{Name: "docs", Owner: owner("docs")},
		{Name: "ops", Owner: owner("ops")},
	}, joins: []*JoinPlan{
		{Name: "b", Repos: []JoinRepo{
			{Name: "api", Owner: owner("api"), From: filepath.Join(cache, "api.git")},
			{Name: "db", Owner: owner("db"), From: filepath.Join(root, "b", "db.git")},
			{Name: "web", Owner: owner("web"), From: filepath.Join(cache, "web.git"), Mirror: true},
		}},
		{Name: "c", Repos: []JoinRepo{
			{Name: "db", Owner: owner("db"), From: filepath.Join(root, "b", "db.git")},
			{Name: "ops", Owner: owner("ops"), From: filepath.Join(root, "c", "ops.git")},
		}},
	}}
	if err := os.MkdirAll(owner("ops"), 0o755); err != nil {
		t.Fatal(err)
	}
	got := map[string]PromoteOwner{}
	for _, o := range summarizeOwners(p) {
		got[o.Name] = o
	}
	if o := got["api"]; !o.Here || o.Copied != "" || len(o.Merged) != 1 {
		t.Fatalf("api: %+v", o)
	}
	if o := got["db"]; o.Copied != filepath.Join(cache, "db.git") || len(o.Merged) != 1 {
		t.Fatalf("db: %+v", o)
	}
	if o := got["web"]; o.Copied != filepath.Join(cache, "web.git") || o.Here || len(o.Merged) != 0 {
		t.Fatalf("web: %+v", o)
	}
	if o := got["docs"]; o.Copied != "" || o.Here || len(o.Merged) != 0 {
		t.Fatalf("docs: %+v", o)
	}
	if o := got["ops"]; !o.Here || o.Copied != "" || len(o.Merged) != 1 {
		t.Fatalf("ops, already in .bare/ and merged from a joining collection: %+v", o)
	}
}

func TestJoinStepsCopyOrMergeEachSourceOnce(t *testing.T) {
	root := t.TempDir()
	owner := filepath.Join(root, ".bare", "api.git")
	shared, other := filepath.Join(root, "cache", "api.git"), filepath.Join(root, "c", "api.git")
	join := func(name, from string, mirror bool) *JoinPlan {
		return &JoinPlan{Root: root, Collection: filepath.Join(root, name), Name: name, Config: ".taba/config", Repos: []JoinRepo{{Name: "api", Owner: owner, From: from, Mirror: mirror}}}
	}
	steps := joinSteps([]*JoinPlan{join("a", shared, true), join("b", shared, false), join("c", other, false), join("d", other, false)}, map[string]bool{})
	counts := map[string]int{}
	for _, s := range steps {
		if s.Path == owner {
			counts[s.Action]++
		}
	}
	if counts["clone"] != 1 || counts["merge"] != 1 {
		t.Fatalf("owner steps: %v", counts)
	}
	if steps := joinSteps([]*JoinPlan{join("b", shared, false)}, map[string]bool{ownerSourceKey(owner, shared): true}); len(steps) == 0 || steps[1].Path == owner {
		t.Fatalf("a source the promotion already copies is merged again: %+v", steps)
	}
}

func TestPromoteSummaryNamesSecretsChanges(t *testing.T) {
	root := t.TempDir()
	put := func(path string) {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put(filepath.Join(root, "src", ".config", "gh", "hosts.yml"))
	put(filepath.Join(root, "a", ".config", "gh", "other.yml"))
	put(filepath.Join(root, "c", ".config", "unused.txt"))
	put(filepath.Join(root, ".config", "api", ".env"))
	p := &PromotePlan{Layout: PromoteParent, Root: root, Name: "src", Source: filepath.Join(root, "src"), Collection: filepath.Join(root, "src"), Secrets: true,
		sourceSecrets: filepath.Join(root, "src", ".config"), projectSecrets: filepath.Join(root, ".config"),
		joins: []*JoinPlan{
			{Name: "a", Collection: filepath.Join(root, "a"), Secrets: filepath.Join(root, "a", ".config"), OwnSecrets: true, secretsWas: filepath.Join(root, "a", ".config")},
			{Name: "b", Collection: filepath.Join(root, "b"), secretsWas: filepath.Join(root, "b", ".config")},
			{Name: "c", Collection: filepath.Join(root, "c"), secretsWas: filepath.Join(root, "vault")},
			{Name: "d", Collection: filepath.Join(root, "d"), secretsWas: filepath.Join(root, ".config")},
		}}
	s := summarizePromotion(p)
	if s.SecretsFiles != 3 || len(s.Members) != 5 {
		t.Fatalf("summary: %+v", s)
	}
	want := []PromoteMember{
		{Name: "src", SecretsChange: SecretsMove, Gains: 2},
		{Name: "a", SecretsChange: SecretsMerge, Gains: 2},
		{Name: "b", Gains: 3, GitHub: true},
		{Name: "c", Gains: 3, GitHub: true, Leftover: filepath.Join(root, "c", ".config")},
		{Name: "d", Gains: 2, GitHub: true},
	}
	for i, w := range want {
		m := s.Members[i]
		if m.Name != w.Name || m.SecretsChange != w.SecretsChange || m.Gains != w.Gains || m.GitHub != w.GitHub || m.Leftover != w.Leftover {
			t.Fatalf("member %d: %+v, want %+v", i, m, w)
		}
	}
}
