package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mattn/go-runewidth"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

var helpWidths = []int{40, 60, 80, 120}

// rootCommandNames is the root command surface that help, completion and
// commands --json expose. Help layout never changes it; it changes only when
// a command is added or removed on purpose.
var rootCommandNames = []string{
	"add-repo", "agent-env", "browse", "catch-up", "checkouts", "commands", "config", "conventions",
	"customize", "dev", "docs", "doctor", "down", "eject", "env", "harness", "host", "init", "logs",
	"mcp", "new", "open", "openclaw", "pr", "project", "projects", "prompts", "publish", "registry",
	"release-notes", "repo", "restart", "retire", "review", "secrets", "skills", "status", "svc", "up",
	"upgrade",
}

func helpTree(t *testing.T) *cobra.Command {
	t.Helper()
	t.Setenv("COLUMNS", "")
	var asJSON bool
	return newRootCommand(&asJSON)
}

func findCommand(t *testing.T, root *cobra.Command, path string) *cobra.Command {
	t.Helper()
	cmd, rest, err := root.Find(strings.Fields(path))
	if err != nil || len(rest) != 0 {
		t.Fatalf("find %q: %v %v", path, rest, err)
	}
	return cmd
}

// helpOutput runs `<args> --help` through cobra, as a user would.
func helpOutput(t *testing.T, root *cobra.Command, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(append(args, "--help"))
	if err := root.Execute(); err != nil {
		t.Fatalf("%v --help: %v", args, err)
	}
	return out.String()
}

func TestRootHelpGroupsCoverEveryCommand(t *testing.T) {
	root := helpTree(t)
	seen := map[string]string{}
	place := func(name, where string) {
		if prior, ok := seen[name]; ok {
			t.Errorf("%s is placed in %q and %q", name, prior, where)
		}
		seen[name] = where
	}
	for _, g := range rootHelpGroups {
		for _, name := range g.commands {
			place(name, g.title)
		}
	}
	for _, name := range rootShortcutOrder {
		place(name, "shortcuts")
	}
	for _, c := range root.Commands() {
		if c.IsAvailableCommand() && c.Name() != "help" {
			if _, ok := seen[c.Name()]; !ok {
				t.Errorf("root command %s has no place in rootHelpGroups or rootShortcutOrder", c.Name())
			}
			delete(seen, c.Name())
		}
	}
	for name := range seen {
		t.Errorf("rootHelpGroups names %s, which is not a visible root command", name)
	}
	if strings.Contains(helpOutput(t, root), "Other commands") {
		t.Error("root help has unplaced commands")
	}
}

func TestRootHelpWorkflowOrder(t *testing.T) {
	root := helpTree(t)
	help := helpOutput(t, root)
	var titles []string
	for _, g := range rootHelpGroups {
		titles = append(titles, g.title+":")
	}
	titles = append(titles, "Shortcuts and aliases:", "Flags:")
	last := -1
	for _, title := range titles {
		i := strings.Index(help, "\n"+title+"\n")
		if i <= last {
			t.Fatalf("%q is missing or out of order in:\n%s", title, help)
		}
		last = i
	}
	for _, g := range rootHelpGroups {
		section := helpSectionText(help, g.title)
		var names []string
		for _, line := range strings.Split(section, "\n") {
			if strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "   ") {
				names = append(names, strings.Fields(line)[0])
			}
		}
		if !slices.Equal(names, g.commands) {
			t.Errorf("%s lists %v, want %v", g.title, names, g.commands)
		}
	}
	for _, planned := range []string{"  adopt ", "  setup ", "  scaffold "} {
		if strings.Contains(help, planned) {
			t.Errorf("root help advertises a planned command %q", planned)
		}
	}
}

// helpSectionText is the body of a titled section, up to the blank line.
func helpSectionText(help, title string) string {
	start := strings.Index(help, "\n"+title+":\n")
	if start < 0 {
		return ""
	}
	body := help[start+len(title)+3:]
	if end := strings.Index(body, "\n\n"); end >= 0 {
		body = body[:end]
	}
	return body
}

func TestHelpShortcutsAreSeparateCommandsNotAliases(t *testing.T) {
	root := helpTree(t)
	name := root.Name()
	want := []string{
		"up                 Shortcut for " + name + " svc up",
		"down               Shortcut for " + name + " svc down",
		"restart            Shortcut for " + name + " svc restart",
		"logs               Shortcut for " + name + " svc logs",
		"projects           Shortcut for " + name + " project list",
		"services, runtime  Aliases of svc",
	}
	got := strings.Split(helpSectionText(helpOutput(t, root), "Shortcuts and aliases"), "\n")
	for i := range got {
		got[i] = strings.TrimPrefix(got[i], "  ")
	}
	if !slices.Equal(got, want) {
		t.Fatalf("shortcuts section:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for _, shortcut := range rootShortcutOrder {
		cmd := findCommand(t, root, shortcut)
		target := findCommand(t, root, cmd.Annotations[shortcutAnnotation])
		if cmd == target || cmd.Parent() != root {
			t.Fatalf("%s is not a separate root command", shortcut)
		}
		if slices.Contains(target.Aliases, shortcut) || len(cmd.Aliases) != 0 {
			t.Errorf("%s is labelled a shortcut but is a parser alias", shortcut)
		}
		if shortcut == "projects" {
			continue // its own description explains the gateway listing
		}
		if cmd.Use != target.Use || cmd.Short != target.Short || flagNames(cmd) != flagNames(target) {
			t.Errorf("%s does not mirror %s: %q/%q, %s/%s", shortcut, target.CommandPath(), cmd.Use, target.Use, flagNames(cmd), flagNames(target))
		}
	}
	for _, alias := range []string{"services", "runtime"} {
		if findCommand(t, root, alias) != findCommand(t, root, "svc") {
			t.Errorf("%s is not a parser alias of svc", alias)
		}
	}
	svcHelp := helpOutput(t, root, "svc")
	for _, want := range []string{"Aliases:\n  svc, services, runtime\n", "  remove      Aliases of svc rm\n", "  ls, list    Aliases of svc status\n"} {
		if !strings.Contains(svcHelp, want) {
			t.Errorf("svc help lacks %q:\n%s", want, svcHelp)
		}
	}
	if strings.Contains(svcHelp, "Shortcut for") {
		t.Errorf("svc help labels a subcommand as a shortcut:\n%s", svcHelp)
	}
}

func flagNames(cmd *cobra.Command) string {
	var names []string
	for _, f := range flagRows(cmd.LocalFlags()) {
		names = append(names, strings.TrimSpace(f.name))
	}
	return strings.Join(names, ",")
}

// TestHelpLeavesCommandSurfaceUnchanged covers what scripts and shells read:
// `commands --json`, completion candidates and the parser.
func TestHelpLeavesCommandSurfaceUnchanged(t *testing.T) {
	root := helpTree(t)
	var listed []string
	for _, c := range root.Commands() {
		if !c.Hidden && c.Name() != "help" {
			listed = append(listed, c.Name())
		}
	}
	if !slices.Equal(listed, rootCommandNames) {
		t.Fatalf("root commands changed:\n got %v\nwant %v", listed, rootCommandNames)
	}

	stdout := captureHelpStdout(t, func() error {
		root.SetArgs([]string{"commands", "--json"})
		return root.Execute()
	})
	var envelope struct {
		OK   bool                `json:"ok"`
		Data []map[string]string `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &envelope); err != nil || !envelope.OK {
		t.Fatalf("commands --json: %v\n%s", err, stdout)
	}
	var names []string
	for _, item := range envelope.Data {
		if len(item) != 2 || item["description"] == "" {
			t.Errorf("commands --json entry changed shape: %v", item)
		}
		names = append(names, item["name"])
	}
	if !slices.Equal(names, rootCommandNames) {
		t.Errorf("commands --json names changed:\n got %v\nwant %v", names, rootCommandNames)
	}

	root = helpTree(t)
	var completion bytes.Buffer
	root.SetOut(&completion)
	root.SetErr(io.Discard)
	root.SetArgs([]string{cobra.ShellCompRequestCmd, ""})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	var candidates []string
	for _, line := range strings.Split(completion.String(), "\n") {
		if line != "" && !strings.HasPrefix(line, ":") {
			candidates = append(candidates, strings.SplitN(line, "\t", 2)[0])
		}
	}
	want := append(slices.Clone(rootCommandNames), "help")
	slices.Sort(want)
	if !slices.Equal(candidates, want) {
		t.Errorf("completion candidates changed:\n got %v\nwant %v", candidates, want)
	}

	root = helpTree(t)
	root.SetArgs([]string{cobra.ShellCompRequestCmd, "svc", "re"})
	completion.Reset()
	root.SetOut(&completion)
	root.SetErr(io.Discard)
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"render\t", "restart\t"} {
		if !strings.Contains(completion.String(), want) {
			t.Errorf("svc completion lacks %q:\n%s", want, completion.String())
		}
	}
}

func captureHelpStdout(t *testing.T, fn func() error) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	saved := os.Stdout
	os.Stdout = w
	done := make(chan string)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	runErr := fn()
	os.Stdout = saved
	_ = w.Close()
	out := <-done
	if runErr != nil {
		t.Fatal(runErr)
	}
	return out
}

// representativeHelp is the root page and nested pages with long names,
// long flags, prose, lists and aligned example tables.
var representativeHelp = []string{
	"", "svc", "svc add", "svc up", "project", "project configure tunnel", "projects",
	"openclaw install", "doctor", "status", "review", "repo base", "upgrade", "dev",
}

func TestHelpFitsWidthWithoutDroppingText(t *testing.T) {
	root := helpTree(t)
	for _, path := range representativeHelp {
		cmd := findCommand(t, root, path)
		for _, width := range helpWidths {
			help := renderHelp(cmd, helpStyle{width: width}, true)
			assertHelpBounds(t, path, width, help)
			// Nothing an author wrote is lost: every description is present
			// once spacing is ignored.
			flat := stripSpace(help)
			texts := []string{cmd.Long, cmd.Example}
			for _, c := range cmd.Commands() {
				if c.IsAvailableCommand() && c.Name() != "help" && c.Annotations[shortcutAnnotation] == "" {
					texts = append(texts, c.Name()+c.Short)
				}
			}
			for _, f := range flagRows(cmd.LocalFlags()) {
				texts = append(texts, f.name+f.desc)
			}
			for _, text := range texts {
				if !strings.Contains(flat, stripSpace(text)) {
					t.Errorf("%q at %d lacks %q:\n%s", path, width, text, help)
				}
			}
		}
	}
}

func assertHelpBounds(t *testing.T, label string, width int, help string) {
	t.Helper()
	if strings.Contains(help, "\x1b") {
		t.Errorf("%s at %d: captured help is styled", label, width)
	}
	for _, line := range strings.Split(help, "\n") {
		if w := runewidth.StringWidth(line); w > width {
			t.Errorf("%s at %d: line of %d columns: %q", label, width, w, line)
		}
		if strings.TrimRight(line, " ") != line {
			t.Errorf("%s at %d: trailing space: %q", label, width, line)
		}
	}
}

func stripSpace(s string) string {
	return strings.Join(strings.Fields(s), "")
}

func TestRootHelpLayoutByWidth(t *testing.T) {
	root := helpTree(t)
	render := func(width int) string { return renderHelp(root, helpStyle{width: width}, true) }

	// Wide enough: one line per command, descriptions in one column.
	wide := render(120)
	descCol := strings.Index(wide, "Create a worktree collection")
	descCol -= strings.LastIndex(wide[:descCol], "\n") + 1
	for _, g := range rootHelpGroups {
		for _, line := range strings.Split(helpSectionText(wide, g.title), "\n") {
			if !strings.HasPrefix(line, "  ") || strings.HasPrefix(line, "   ") {
				t.Errorf("120 columns: %s wraps or is not a row: %q", g.title, line)
			}
			if runewidth.StringWidth(line[:descCol]) != descCol || line[descCol-1] != ' ' || line[descCol] == ' ' {
				t.Errorf("120 columns: description not at column %d: %q", descCol, line)
			}
		}
	}

	// 60 and 80: two columns, a long description continues under itself.
	for _, width := range []int{60, 80} {
		help := render(width)
		lines := strings.Split(helpSectionText(help, "Start and finish work"), "\n")
		if !strings.HasPrefix(lines[0], "  new") || !strings.HasSuffix(lines[0], "Create a worktree collection") {
			t.Fatalf("%d columns: first row %q", width, lines[0])
		}
		continued := false
		for _, line := range lines {
			if strings.HasPrefix(line, strings.Repeat(" ", descCol)) {
				continued = true
				if line[descCol] == ' ' {
					t.Errorf("%d columns: continuation not aligned at %d: %q", width, descCol, line)
				}
			} else if !regexp.MustCompile(`^  \S+ +\S`).MatchString(line) {
				t.Errorf("%d columns: unexpected line %q", width, line)
			}
		}
		if !continued {
			t.Errorf("%d columns: no wrapped description to check:\n%s", width, help)
		}
	}

	// 40: stacked, each name alone with its description indented below.
	narrow := render(40)
	for _, want := range []string{
		"\n  new\n      Create a worktree collection\n",
		"\n  init\n      Set up a project here: detect the\n      folder and offer what fits\n",
		"\n  up\n      Shortcut for " + root.Name() + " svc up\n",
		"\n  services, runtime\n      Aliases of svc\n",
		"\n  --json\n      Emit a JSON result\n",
	} {
		if !strings.Contains(narrow, want) {
			t.Errorf("40 columns lacks %q:\n%s", want, narrow)
		}
	}
}

func TestNestedHelpMatchesRootLayout(t *testing.T) {
	root := helpTree(t)
	for _, path := range []string{"project", "svc", "repo base", "review"} {
		help := renderHelp(findCommand(t, root, path), helpStyle{width: 80}, true)
		for _, want := range []string{"\nUsage:\n", "\nCommands:\n", "\nFlags:\n", "\nGlobal flags:\n", "[command] --help\" for more information"} {
			if !strings.Contains(help, want) {
				t.Errorf("%s help lacks %q:\n%s", path, want, help)
			}
		}
	}
	project := renderHelp(findCommand(t, root, "project"), helpStyle{width: 80}, true)
	for _, want := range []string{"  configure   Write a project default\n", "  init        Set up a project", "  list        List projects", "  show        Show where"} {
		if !strings.Contains(project, want) {
			t.Errorf("project help lacks %q:\n%s", want, project)
		}
	}
	for _, unwanted := range []string{"  adopt ", "  scaffold "} {
		if strings.Contains(project, unwanted) {
			t.Errorf("project help advertises %q:\n%s", unwanted, project)
		}
	}
	// Example tables stay aligned where they fit and stack as a block where
	// they do not.
	svc := findCommand(t, root, "svc")
	wide := renderHelp(svc, helpStyle{width: 120}, true)
	if !regexp.MustCompile(`\n  \S+ svc rm web {19}stop and remove\n`).MatchString(wide) {
		t.Errorf("120 columns: svc example table not verbatim:\n%s", wide)
	}
	narrow := renderHelp(svc, helpStyle{width: 60}, true)
	if !strings.Contains(narrow, " svc rm web\n      stop and remove\n") || !strings.Contains(narrow, " svc tunnel web --stop\n      close it\n") {
		t.Errorf("60 columns: svc example table not stacked:\n%s", narrow)
	}
}

func TestHelpWrapsUnicodeAndLongNames(t *testing.T) {
	root := &cobra.Command{Use: "demo", Short: "Démo für schmale Terminals — 日本語の説明も含む"}
	root.AddCommand(
		&cobra.Command{Use: "größe", Short: "Prüft Größen und Breiten: 日本語のテキストは一文字で二列を使います", Run: func(*cobra.Command, []string) {}},
		&cobra.Command{Use: "an-exceptionally-long-command-name", Short: "A name wider than the name column puts its description on the next line", Run: func(*cobra.Command, []string) {}},
		&cobra.Command{Use: "emoji", Short: "Marks 🚀 and ✅ wrap as wide cells without splitting a rune", Run: func(*cobra.Command, []string) {}},
	)
	root.Flags().String("ünicode-flag", "wert", "Ein Flag mit Umlauten im Namen und einem Standardwert")
	installHelp(root)
	for _, width := range helpWidths {
		help := renderHelp(root, helpStyle{width: width}, true)
		assertHelpBounds(t, "unicode", width, help)
		for _, c := range root.Commands() {
			if !strings.Contains(stripSpace(help), stripSpace(c.Name()+c.Short)) {
				t.Errorf("%d columns lacks %s:\n%s", width, c.Name(), help)
			}
		}
		if !strings.Contains(stripSpace(help), `(default"wert")`) {
			t.Errorf("%d columns lacks the flag default:\n%s", width, help)
		}
	}
	help := renderHelp(root, helpStyle{width: 80}, true)
	if !strings.Contains(help, "\n  an-exceptionally-long-command-name\n              A name wider") {
		t.Errorf("long name does not hang its description:\n%s", help)
	}
	if !regexp.MustCompile(`\n  größe {7}Prüft Größen`).MatchString(help) {
		t.Errorf("umlauts are not aligned by display width:\n%s", help)
	}
}

func TestWrapWords(t *testing.T) {
	for _, tc := range []struct {
		text  string
		width int
		want  []string
	}{
		{"one two three", 7, []string{"one two", "three"}},
		{"supercalifragilistic word", 8, []string{"supercal", "ifragili", "stic", "word"}},
		{"日本語の説明", 5, []string{"日本", "語の", "説明"}},
		{`then "openclaw plugins reload x" so`, 28, []string{"then", `"openclaw plugins reload x"`, "so"}},
		{`a "quoted phrase far too long for the line" b`, 12, []string{`a "quoted`, "phrase far", "too long for", "the line\" b"}},
		{"", 10, []string{""}},
	} {
		if got := wrapWords(tc.text, tc.width); !slices.Equal(got, tc.want) {
			t.Errorf("wrapWords(%q, %d) = %q, want %q", tc.text, tc.width, got, tc.want)
		}
	}
}

func TestWrapTextKeepsBreakAfterColon(t *testing.T) {
	text := "- an item whose continuation\n  ends in a colon:\n  the next line\nPlain line:\nnext"
	want := "- an item whose continuation ends in a colon:\n  the next line\nPlain line:\nnext\n"
	if got := wrapText(text, 80); got != want {
		t.Errorf("wrapText:\n%s\nwant:\n%s", got, want)
	}
}

func TestWrapTextKeepsStructure(t *testing.T) {
	text := "First paragraph is\nhard wrapped here.\nUsage notes:\n- an item that is long\n  and continues\n- another\n\n  cmd one       comment one\n  cmd two       comment two"
	want := "First paragraph is hard wrapped here.\nUsage notes:\n- an item that is long and continues\n- another\n\n  cmd one       comment one\n  cmd two       comment two\n"
	if got := wrapText(text, 40); got != want {
		t.Errorf("wrapText at 40:\n%s\nwant:\n%s", got, want)
	}
	stacked := "First paragraph is\nhard wrapped here.\nUsage notes:\n- an item that is\n  long and continues\n- another\n\n  cmd one\n      comment one\n  cmd two\n      comment two\n"
	if got := wrapText(text, 20); got != stacked {
		t.Errorf("wrapText at 20:\n%s\nwant:\n%s", got, stacked)
	}
}

func TestHelpStyleIsDeterministicWhenCaptured(t *testing.T) {
	var buf bytes.Buffer
	t.Setenv("NO_COLOR", "")
	t.Setenv("COLUMNS", "")
	if got := helpStyleFor(&buf); got != (helpStyle{width: 80}) {
		t.Errorf("captured help style = %+v, want 80 columns unstyled", got)
	}
	t.Setenv("COLUMNS", "60")
	if got := helpStyleFor(&buf); got != (helpStyle{width: 60}) {
		t.Errorf("COLUMNS=60 help style = %+v", got)
	}
	t.Setenv("COLUMNS", "5")
	if got := helpStyleFor(&buf); got.width != helpMinWidth {
		t.Errorf("COLUMNS=5 width = %d, want %d", got.width, helpMinWidth)
	}
	t.Setenv("COLUMNS", "wide")
	if got := helpStyleFor(&buf); got.width != 80 {
		t.Errorf("COLUMNS=wide width = %d", got.width)
	}
	root := helpTree(t)
	bold := renderHelp(root, helpStyle{width: 80, bold: true}, true)
	plain := renderHelp(root, helpStyle{width: 80}, true)
	if !strings.Contains(bold, "\x1b[1mServices\x1b[0m:\n") || regexp.MustCompile("\x1b\\[[0-9;]*m").ReplaceAllString(bold, "") != plain {
		t.Errorf("styling changes more than headings:\n%q", bold)
	}
	// Captured help through cobra equals the plain rendering at 80 columns.
	if got := helpOutput(t, root); got != plain {
		t.Errorf("captured --help differs from the 80-column rendering")
	}
}

func TestHelpStyleDecision(t *testing.T) {
	env := func(vars map[string]string) func(string) string {
		return func(k string) string { return vars[k] }
	}
	for _, tc := range []struct {
		name      string
		terminal  bool
		termWidth int
		vars      map[string]string
		want      helpStyle
	}{
		{"terminal", true, 100, nil, helpStyle{width: 100, bold: true}},
		{"terminal wins over COLUMNS", true, 100, map[string]string{"COLUMNS": "60"}, helpStyle{width: 100, bold: true}},
		{"terminal of unknown size", true, 0, map[string]string{"COLUMNS": "70"}, helpStyle{width: 70, bold: true}},
		{"terminal of unknown size without COLUMNS", true, 0, nil, helpStyle{width: 80, bold: true}},
		{"NO_COLOR", true, 100, map[string]string{"NO_COLOR": "1"}, helpStyle{width: 100}},
		{"TERM=dumb", true, 100, map[string]string{"TERM": "dumb"}, helpStyle{width: 100}},
		{"tiny terminal", true, 12, nil, helpStyle{width: helpMinWidth, bold: true}},
		{"captured", false, 0, nil, helpStyle{width: 80}},
		{"captured with COLUMNS", false, 0, map[string]string{"COLUMNS": " 60 "}, helpStyle{width: 60}},
		{"captured ignores a bogus COLUMNS", false, 0, map[string]string{"COLUMNS": "-3"}, helpStyle{width: 80}},
	} {
		if got := helpStyleFrom(tc.terminal, tc.termWidth, env(tc.vars)); got != tc.want {
			t.Errorf("%s: %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

// TestHelpFlagRows pins the rows the installed help prints for flags and
// checks that hidden and deprecated flags are left out, as pflag does.
func TestHelpFlagRows(t *testing.T) {
	root := &cobra.Command{Use: "demo", SilenceUsage: true}
	cmd := &cobra.Command{Use: "run", Run: func(*cobra.Command, []string) {}}
	cmd.Flags().BoolP("force", "f", false, "Overwrite")
	cmd.Flags().String("name", "", "A `label` to use")
	cmd.Flags().String("mode", "auto", "Mode")
	cmd.Flags().Int("tries", 3, "Attempts")
	cmd.Flags().Duration("wait", 0, "Wait")
	cmd.Flags().StringSlice("tag", nil, "Tags")
	cmd.Flags().String("color", "", "Color")
	cmd.Flags().Lookup("color").NoOptDefVal = "always"
	cmd.Flags().Bool("secret", false, "Hidden")
	_ = cmd.Flags().MarkHidden("secret")
	cmd.Flags().Bool("old", false, "Deprecated")
	_ = cmd.Flags().MarkDeprecated("old", "use --force")
	root.AddCommand(cmd)
	installHelp(root)
	help := helpOutput(t, root, "run")
	want := `Flags:
      --color string[="always"]
                       Color
  -f, --force          Overwrite
  -h, --help           help for run
      --mode string    Mode (default "auto")
      --name label     A label to use
      --tag strings    Tags
      --tries int      Attempts (default 3)
      --wait duration  Wait
`
	if !strings.Contains(help, want) {
		t.Errorf("flag rows:\n%s\nwant:\n%s", help, want)
	}
	// The same flag specs and usage as pflag's own listing.
	var pflagRows []string
	for _, line := range strings.Split(strings.TrimRight(cmd.LocalFlags().FlagUsagesWrapped(0), "\n"), "\n") {
		pflagRows = append(pflagRows, strings.Join(strings.Fields(line), " "))
	}
	var rows []string
	for _, r := range flagRows(cmd.LocalFlags()) {
		rows = append(rows, strings.Join(strings.Fields(r.name+" "+r.desc), " "))
	}
	if !slices.Equal(rows, pflagRows) {
		t.Errorf("flag rows differ from pflag:\n got %q\nwant %q", rows, pflagRows)
	}
	for _, unwanted := range []string{"--secret", "--old"} {
		if strings.Contains(help, unwanted) {
			t.Errorf("help shows %s:\n%s", unwanted, help)
		}
	}
}

func TestWrapHangingKeepsSplitWordsWhole(t *testing.T) {
	word := strings.Repeat("x", 25)
	got := wrapHanging("a "+word, 2, 4, 12)
	want := "  a\n    xxxxxxxx\n    xxxxxxxx\n    xxxxxxxx\n    x\n"
	if got != want {
		t.Errorf("wrapHanging:\n%q\nwant\n%q", got, want)
	}
	if stripSpace(got) != "a"+word {
		t.Errorf("a split word gained a space: %q", got)
	}
}

// TestHelpFlagRowsMatchPflagAcrossTree compares every command's flag rows with
// pflag's own listing, so no flag, value name or default is lost or invented.
func TestHelpFlagRowsMatchPflagAcrossTree(t *testing.T) {
	root := helpTree(t)
	var walk func(*cobra.Command)
	walk = func(cmd *cobra.Command) {
		cmd.InitDefaultHelpFlag()
		for _, flags := range []*pflag.FlagSet{cmd.LocalFlags(), cmd.InheritedFlags()} {
			var want, got []string
			for _, line := range strings.Split(strings.TrimRight(flags.FlagUsagesWrapped(0), "\n"), "\n") {
				if line != "" {
					want = append(want, strings.Join(strings.Fields(line), " "))
				}
			}
			for _, r := range flagRows(flags) {
				got = append(got, strings.Join(strings.Fields(r.name+" "+r.desc), " "))
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s flag rows differ from pflag:\n got %q\nwant %q", cmd.CommandPath(), got, want)
			}
		}
		for _, c := range cmd.Commands() {
			walk(c)
		}
	}
	walk(root)
}
