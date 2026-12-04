package taba

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigRequirementsFileOnlyExampleNeedsNoSource(t *testing.T) {
	data, err := os.ReadFile("testdata/config_requirements/files-only.env.example")
	if err != nil {
		t.Fatal(err)
	}
	schema, err := ParseConfigRequirements(".env.example", strings.NewReader(string(data)))
	if err != nil {
		t.Fatalf("source-free file declarations rejected: %v", err)
	}
	if len(schema.Sources.Files) != 0 || len(schema.Requirements) != 2 {
		t.Fatalf("unexpected schema: %+v", schema)
	}
	// The documented single-line example validates as written.
	doc := "# taba:requirements v1\n# taba:file {\"file\":\"certs/test.pem\",\"kind\":\"secret\",\"purpose\":\"Authenticate integration tests\",\"affects\":\"full integration\",\"required\":\"optional\",\"scope\":\"collection\",\"example\":\"placeholder\",\"hint\":\"Request a development certificate from the service owner\",\"doc\":\"docs/testing.md\"}\n"
	if _, err := ParseConfigRequirements(".env.example", strings.NewReader(doc)); err != nil {
		t.Fatalf("documented file example rejected: %v", err)
	}
	// Keys still need a source that says which actual files hold them.
	keys := doc + "# taba:require {\"kind\":\"config\",\"purpose\":\"p\",\"affects\":\"a\",\"required\":\"required\",\"scope\":\"collection\",\"example\":\"nonsecret-default\",\"hint\":\"h\",\"doc\":\"d\"}\nNAME=value\n"
	if _, err := ParseConfigRequirements(".env.example", strings.NewReader(keys)); err == nil || err.(*RequirementError).Code != "invalid-key-declaration" {
		t.Fatalf("source-free key declaration accepted: %v", err)
	}
	// A source may not follow requirements, with or without keys.
	late := doc + "# taba:source {\"files\":[{\"path\":\".env\",\"scope\":\"collection\",\"format\":\"dotenv\"}]}\n"
	if _, err := ParseConfigRequirements(".env.example", strings.NewReader(late)); err == nil || err.(*RequirementError).Code != "invalid-source-declaration" {
		t.Fatalf("late source accepted: %v", err)
	}
}

func TestConfigRequirementsPropertiesExample(t *testing.T) {
	data, err := os.ReadFile("testdata/config_requirements/local.properties.example")
	if err != nil {
		t.Fatal(err)
	}
	schema, err := ParseConfigRequirements("local.properties.example", strings.NewReader(string(data)))
	if err != nil {
		t.Fatalf("properties example rejected: %v", err)
	}
	if len(schema.Sources.Files) != 2 || schema.Sources.Files[0] != (RequirementSource{Path: "local.properties", Scope: "project", Format: "properties"}) || schema.Sources.Files[1] != (RequirementSource{Path: "local.properties", Scope: "collection", Format: "properties", fallback: true}) {
		t.Fatalf("actual file not derived from the example name: %+v", schema.Sources)
	}
	want := map[string][3]string{
		"registry.username": {"secret", "required", "placeholder"},
		"registry.token":    {"secret", "required", "placeholder"},
		"sdk.dir":           {"config", "required", "nonsecret-default"},
		"build.cache.token": {"secret", "optional", "placeholder"},
		"build.parallel":    {"config", "optional", "nonsecret-default"},
		"gradle.daemon":     {"config", "optional", "nonsecret-default"},
	}
	if len(schema.Requirements) != len(want) {
		t.Fatalf("requirements: %+v", schema.Requirements)
	}
	for _, r := range schema.Requirements {
		if got := [3]string{r.Kind, r.Required, r.Example}; got != want[r.Name] || r.Scope != "project" || r.File != "" {
			t.Fatalf("%s: %+v", r.Name, r)
		}
	}
	if schema.placeholders["registry.token"] != "<token with read:packages>" || schema.placeholders["build.cache.token"] != "<cache token>" || len(schema.placeholders) != 3 {
		t.Fatalf("placeholders: %+v", schema.placeholders)
	}
	// The example is an ordinary file: comments are free text, nothing needs a
	// header, and only a comment starting with "optional" right above a key
	// changes it.
	for name, tc := range map[string]struct {
		body     string
		required map[string]string
	}{
		"no header":           {"token=<token>\n", map[string]string{"token": "required"}},
		"tool comments":       {"# taba:requirements v1\n# taba: optional\ntoken=<token>\n", map[string]string{"token": "required"}},
		"optional variants":   {"# Optional - CI only\na=<x>\n!optional\nb=\n# optionally rotated\nc=<x>\n", map[string]string{"a": "optional", "b": "optional", "c": "required"}},
		"optional in a block": {"# optional: release builds\n# ask the release team\nsign.key=<key>\n", map[string]string{"sign.key": "optional"}},
		"blank line ends it":  {"# optional\n\nsign.key=<key>\n", map[string]string{"sign.key": "required"}},
		"one key only":        {"# optional\na=<x>\nb=<y>\n", map[string]string{"a": "optional", "b": "required"}},
		"repeated key":        {"token=<token>\ntoken=default\n", map[string]string{"token": "optional"}},
		"unsupported key":     {"weird\\ key=<x>\n.dot=<x>\nok=<x>\n", map[string]string{"ok": "required"}},
		"no keys":             {"# nothing to configure\n", map[string]string{}},
		"empty means fill in": {"a=\nb= \\\n\n", map[string]string{"a": "required", "b": "required"}},
	} {
		schema, err := ParseConfigRequirements("local.properties.example", strings.NewReader(tc.body))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		got := map[string]string{}
		for _, r := range schema.Requirements {
			got[r.Name] = r.Required
		}
		if len(got) != len(tc.required) || len(got) != len(schema.Requirements) {
			t.Errorf("%s: %+v", name, schema.Requirements)
		}
		for k, v := range tc.required {
			if got[k] != v {
				t.Errorf("%s: %s is %q, want %q", name, k, got[k], v)
			}
		}
	}
	if schema, _ := ParseConfigRequirements("local.properties.example", strings.NewReader("token=<token>\ntoken=default\n")); len(schema.placeholders) != 0 {
		t.Errorf("overridden placeholder kept: %+v", schema.placeholders)
	}
	if _, err := ParseConfigRequirements("local.properties.example", strings.NewReader("bad=\\u12\n")); err == nil || err.(*RequirementError).Code != "malformed-example-assignment" {
		t.Errorf("malformed example: %v", err)
	}
	for _, name := range []string{"local.properties.example.example", "local.yaml.example", "/abs/local.properties.example", ".properties.example"} {
		if _, err := ParseConfigRequirements(name, strings.NewReader(string(data))); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestConfigRequirementsPropertiesInput(t *testing.T) {
	body := strings.Join([]string{
		"# comment = ignored",
		"   ! also a comment",
		"registry.username=synthetic-user",
		"registry.token : synthetic-token-canary",
		"sdk.dir /opt/sdk",
		"escaped\\.key=a\\tb\\u0041",
		"controls=\\n\\r\\f",
		"even=b\\\\",
		"after.even=kept",
		"continued=first\\",
		"    second",
		"empty=",
		"bare",
		"registry.username=last-wins",
		"weird\\ key=ignored",
	}, "\n")
	values, err := ParsePropertiesInput(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{
		"registry.username": "last-wins",
		"registry.token":    "synthetic-token-canary",
		"sdk.dir":           "/opt/sdk",
		"escaped.key":       "a\tbA",
		"controls":          "\n\r\f",
		"even":              "b\\",
		"after.even":        "kept",
		"continued":         "firstsecond",
		"empty":             "",
		"bare":              "",
	} {
		if got, ok := values[k]; !ok || got != v {
			t.Errorf("%s = %q (%v), want %q", k, got, ok, v)
		}
	}
	if _, ok := values["weird key"]; ok {
		t.Error("key outside the supported name set retained")
	}
	if _, err := ParsePropertiesInput(strings.NewReader("bad=\\u12\n")); err == nil {
		t.Error("malformed unicode escape accepted")
	}
	long := "key=" + strings.Repeat("x", requirementMaxLine) + "\n"
	if _, err := ParsePropertiesInput(strings.NewReader(long)); err == nil || err.(*RequirementError).Code != "input-line-too-large" {
		t.Errorf("long input line: %v", err)
	}
	if _, err := ParseConfigRequirements("local.properties.example", strings.NewReader(long)); err == nil || err.(*RequirementError).Code != "example-line-too-large" {
		t.Errorf("long example line: %v", err)
	}
	big := strings.Repeat("# filler\n", requirementMaxBytes/9+1)
	if _, err := ParsePropertiesInput(strings.NewReader(big)); err == nil || err.(*RequirementError).Code != "input-too-large" {
		t.Errorf("large input: %v", err)
	}
	if _, err := ParseConfigRequirements("local.properties.example", strings.NewReader(big)); err == nil || err.(*RequirementError).Code != "example-too-large" {
		t.Errorf("large example: %v", err)
	}
}

func TestConfigRequirementsPropertiesInventoryPerKey(t *testing.T) {
	data, err := os.ReadFile("testdata/config_requirements/local.properties.example")
	if err != nil {
		t.Fatal(err)
	}
	schema, err := ParseConfigRequirements("local.properties.example", strings.NewReader(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	inputs := []RequirementInput{
		{Source: schema.Sources.Files[0], State: "inspected", Values: map[string]string{
			"registry.username": "synthetic-user-canary",
			"registry.token":    "<token with read:packages>",
			"sdk.dir":           "",
			"gradle.daemon":     "enabled",
			"unlisted.key":      "synthetic-unlisted-canary",
		}},
		{Source: schema.Sources.Files[1], State: "missing"},
	}
	items := ConfigRequirementsInventory(schema, inputs, nil, nil)
	for name, state := range map[string]string{
		"registry.username": "present",
		"registry.token":    "placeholder",
		"sdk.dir":           "empty",
		"build.cache.token": "missing",
		"build.parallel":    "missing",
		"gradle.daemon":     "present",
	} {
		if got := requirementItem(t, items, name); got.State != state || got.Source != "local.properties" {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// A whole properties file is not an owned key namespace: keys the example does
	// not list are not reported as undocumented.
	for _, item := range items {
		if item.Name == "unlisted.key" {
			t.Fatal("unlisted properties key reported")
		}
	}
	encoded, _ := json.Marshal(items)
	for _, canary := range []string{"synthetic-user-canary", "synthetic-unlisted-canary", "token with read"} {
		if strings.Contains(string(encoded), canary) {
			t.Fatalf("value leaked: %s", canary)
		}
	}
}

func requirementsExampleCollection(t *testing.T, example string) (*Context, string) {
	t.Helper()
	for _, name := range rootAliases {
		t.Setenv(name, "")
	}
	c := fixture(t)
	repo := filepath.Join(c.Collection, "widget")
	if err := os.MkdirAll(repo, 0755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", repo, "init", "-q").CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	data, err := os.ReadFile(filepath.Join("testdata/config_requirements", example))
	if err != nil {
		t.Fatal(err)
	}
	name := example
	if strings.HasSuffix(example, ".env.example") {
		name = ".env.example"
	}
	fixtureFile(t, filepath.Join(repo, name), string(data), 0644)
	if out, err := exec.Command("git", "-C", repo, "add", name).CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	return c, repo
}

func TestConfigRequirementsFileOnlyExampleInCollection(t *testing.T) {
	c, _ := requirementsExampleCollection(t, "files-only.env.example")
	inv, err := c.ListConfigRequirements(RequirementsOptions{Lint: true})
	if err != nil || !inv.LintOK || len(inv.Diagnostics) != 0 || len(inv.Items) != 2 {
		t.Fatalf("source-free example failed lint: %+v %v", inv, err)
	}
	// Fresh setup: the required project file is missing.
	inv, err = c.ListConfigRequirements(RequirementsOptions{})
	if err != nil || inv.ReadinessOK || requirementItem(t, inv.Items, "local.properties").State != "missing" {
		t.Fatalf("fresh setup ready: %+v %v", inv, err)
	}
	// Providing the control-root file is the only change needed.
	fixtureFile(t, filepath.Join(c.ConfigRoot, "widget", "local.properties"), "registry.token=synthetic-file-canary\n", 0600)
	inv, err = c.ListConfigRequirements(RequirementsOptions{})
	if err != nil || !inv.ReadinessOK {
		t.Fatalf("control-root file not ready: %+v %v", inv, err)
	}
	if item := requirementItem(t, inv.Items, "local.properties"); item.State != "present" || item.Provenance != "receiving-project-file" {
		t.Fatalf("file provenance: %+v", item)
	}
	if item := requirementItem(t, inv.Items, "certs/test.pem"); item.State != "missing" || item.Required != "optional" {
		t.Fatalf("optional file: %+v", item)
	}
	encoded, _ := json.Marshal(inv)
	if strings.Contains(string(encoded), "synthetic-file-canary") {
		t.Fatal("opaque contents leaked")
	}
}

func TestConfigRequirementsPropertiesControlRootThenWorktree(t *testing.T) {
	c, repo := requirementsExampleCollection(t, "local.properties.example")
	// Discovery stays bounded to tracked root examples: nested and untracked
	// ones need an explicit --example.
	fixtureFile(t, filepath.Join(repo, "sub", "nested.properties.example"), "nested.key=<x>\n", 0644)
	fixtureFile(t, filepath.Join(repo, "untracked.properties.example"), "untracked.key=<x>\n", 0644)
	if out, err := exec.Command("git", "-C", repo, "add", "sub/nested.properties.example").CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	if inv, err := c.ListConfigRequirements(RequirementsOptions{Examples: []string{"widget:sub/nested.properties.example"}, Lint: true}); err != nil || !inv.LintOK || len(inv.Items) != 1 {
		t.Fatalf("explicit nested example: %+v %v", inv, err)
	}
	// Static lint is credential-free and discovers the tracked root example.
	inv, err := c.ListConfigRequirements(RequirementsOptions{Lint: true})
	if err != nil || !inv.LintOK || len(inv.Items) != 6 {
		t.Fatalf("properties lint: %+v %v", inv, err)
	}
	standalone, err := LintRepositoryRequirements(repo, nil)
	if err != nil || !standalone.LintOK || len(standalone.Items) != 6 {
		t.Fatalf("standalone properties lint: %+v %v", standalone, err)
	}
	// Fresh setup: every key is missing, per key; only required ones fail.
	inv, err = c.ListConfigRequirements(RequirementsOptions{})
	if err != nil || inv.ReadinessOK {
		t.Fatalf("fresh setup ready: %+v %v", inv, err)
	}
	for _, name := range []string{"registry.username", "registry.token", "sdk.dir", "gradle.daemon"} {
		if requirementItem(t, inv.Items, name).State != "missing" {
			t.Fatalf("%s not missing: %+v", name, inv.Items)
		}
	}
	// A worktree-only file is used when the control root has none.
	worktree := filepath.Join(repo, "local.properties")
	fixtureFile(t, worktree, "registry.username=synthetic-worktree-canary\nregistry.token=<token with read:packages>\nsdk.dir=/opt/sdk\ngradle.daemon=enabled\n", 0600)
	inv, err = c.ListConfigRequirements(RequirementsOptions{})
	if err != nil || inv.ReadinessOK {
		t.Fatalf("placeholder token ready: %+v %v", inv, err)
	}
	if item := requirementItem(t, inv.Items, "registry.token"); item.State != "placeholder" || item.Provenance != "collection-repository-file" || item.Scope != "collection" {
		t.Fatalf("worktree placeholder: %+v", item)
	}
	if item := requirementItem(t, inv.Items, "registry.username"); item.State != "present" || item.Provenance != "collection-repository-file" {
		t.Fatalf("worktree present: %+v", item)
	}
	// The control root wins, the way secrets link provides it.
	project := filepath.Join(c.ConfigRoot, "widget", "local.properties")
	fixtureFile(t, project, "registry.username=synthetic-user-canary\nregistry.token: synthetic-token-canary\nsdk.dir=/opt/sdk\ngradle.daemon=enabled\n", 0600)
	inv, err = c.ListConfigRequirements(RequirementsOptions{})
	if err != nil || !inv.ReadinessOK || !inv.LintOK {
		t.Fatalf("control-root file not ready: %+v %v", inv, err)
	}
	for _, name := range []string{"registry.username", "registry.token", "sdk.dir", "gradle.daemon"} {
		if item := requirementItem(t, inv.Items, name); item.State != "present" || item.Provenance != "receiving-project-file" || item.Scope != "project" || item.Declaration != "local.properties.example" {
			t.Fatalf("%s: %+v", name, item)
		}
	}
	// Optional keys stay distinguishable and do not fail readiness.
	if item := requirementItem(t, inv.Items, "build.cache.token"); item.State != "missing" || item.Required != "optional" || item.Kind != "secret" {
		t.Fatalf("optional secret: %+v", item)
	}
	// A missing required key in the control root is not hidden by the worktree.
	fixtureFile(t, project, "registry.username=synthetic-user-canary\nsdk.dir=/opt/sdk\ngradle.daemon=enabled\n", 0600)
	inv, err = c.ListConfigRequirements(RequirementsOptions{})
	if err != nil || inv.ReadinessOK || requirementItem(t, inv.Items, "registry.token").State != "missing" {
		t.Fatalf("missing control-root key hidden: %+v %v", inv, err)
	}
	// An unverifiable control-root entry is not skipped in favour of a
	// complete worktree copy: the keys stay unverified.
	if err := os.Remove(project); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(project, 0755); err != nil {
		t.Fatal(err)
	}
	fixtureFile(t, worktree, "registry.username=synthetic-worktree-canary\nregistry.token=synthetic-worktree-canary\nsdk.dir=/opt/sdk\ngradle.daemon=enabled\n", 0600)
	inv, err = c.ListConfigRequirements(RequirementsOptions{})
	if err != nil || inv.ReadinessOK || requirementItem(t, inv.Items, "registry.token").State != "unverified" {
		t.Fatalf("unverified control root bypassed: %+v %v", inv, err)
	}
	if err := os.Remove(project); err != nil {
		t.Fatal(err)
	}
	fixtureFile(t, project, "registry.username=synthetic-user-canary\nsdk.dir=/opt/sdk\ngradle.daemon=enabled\n", 0600)
	// A secrets-link symlink from the worktree into the control root is the same file.
	if err := os.Remove(worktree); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(project, worktree); err != nil {
		t.Fatal(err)
	}
	inv, err = c.ListConfigRequirements(RequirementsOptions{Lint: true})
	if err != nil || !inv.LintOK || requirementItem(t, inv.Items, "registry.token").State != "missing" {
		t.Fatalf("linked actual file: %+v %v", inv, err)
	}
	encoded, _ := json.Marshal(inv)
	for _, canary := range []string{"synthetic-user-canary", "synthetic-token-canary", "synthetic-worktree-canary", "/opt/sdk"} {
		if strings.Contains(string(encoded), canary) {
			t.Fatalf("value leaked: %s", canary)
		}
	}
}

func TestConfigRequirementsHarnessIgnore(t *testing.T) {
	c, repo := requirementsExampleCollection(t, "local.properties.example")
	fixtureFile(t, filepath.Join(repo, "tool.properties.example"), "tool.token=<token>\n", 0644)
	if out, err := exec.Command("git", "-C", repo, "add", "tool.properties.example").CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	inv, err := c.ListConfigRequirements(RequirementsOptions{})
	if err != nil || len(inv.Items) != 7 {
		t.Fatalf("before ignore: %+v %v", inv, err)
	}
	// A harness can keep doctor from reading an example that is not a local
	// configuration template, without changing the repository.
	c.Config.Requirements.Ignore = []string{"widget:tool.*.example", "harness:local.properties.example"}
	inv, err = c.ListConfigRequirements(RequirementsOptions{})
	if err != nil || len(inv.Items) != 6 || len(inv.Diagnostics) != 0 {
		t.Fatalf("ignored example still read: %+v %v", inv, err)
	}
	for _, item := range inv.Items {
		if item.Declaration != "local.properties.example" {
			t.Fatalf("ignored example still read: %+v", item)
		}
	}
	// An explicit selection is still read.
	inv, err = c.ListConfigRequirements(RequirementsOptions{Examples: []string{"widget:tool.properties.example"}})
	if err != nil || len(inv.Items) != 1 {
		t.Fatalf("explicit selection of an ignored example: %+v %v", inv, err)
	}
	for _, bad := range []string{"widget", "widget:", "widget:[", "widget:/abs", "other:local.properties.example"} {
		c.Config.Requirements.Ignore = []string{bad}
		if _, err := c.ListConfigRequirements(RequirementsOptions{}); err == nil {
			t.Errorf("ignore entry %q accepted", bad)
		}
	}
	// Entries match through aliases and the `harness` name, keyed by the
	// canonical repository name.
	for i := range c.Registry.Repos {
		if c.Registry.Repos[i].Name == "widget" {
			c.Registry.Repos[i].Aliases = []string{"gadget"}
		}
	}
	c.Config.Requirements.Ignore = []string{"gadget:tool.*.example", "harness:*.env.example"}
	ignore, err := c.requirementsIgnore("harness-example")
	if err != nil || len(ignore) != 2 || ignore["widget"][0] != "tool.*.example" || ignore["harness-example"][0] != "*.env.example" {
		t.Fatalf("alias and harness matching: %v %v", ignore, err)
	}
	inv, err = c.ListConfigRequirements(RequirementsOptions{})
	if err != nil || len(inv.Items) != 6 {
		t.Fatalf("alias entry not applied: %+v %v", inv, err)
	}
}
