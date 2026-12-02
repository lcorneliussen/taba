package main

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/term"
	"github.com/mattn/go-runewidth"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// Help is a presentation of the command tree, not part of it: grouping,
// shortcut labels and wrapping change what help prints, never which commands,
// flags, completions or `commands --json` entries exist.

// shortcutAnnotation marks a separate command that runs another command
// unchanged. Its value is the canonical command path below the root, such as
// "svc up". Parser aliases (cobra's Aliases) are a different thing: one
// command answering to several names.
const shortcutAnnotation = "taba.help.shortcut-for"

type helpGroup struct {
	title    string
	commands []string
}

// rootHelpGroups orders the root help by workflow: start and finish a task,
// look around it, run its services, publish it, configure it, maintain the
// tool. A visible root command missing here is listed under "Other commands",
// and TestRootHelpGroupsCoverEveryCommand fails until it is placed.
var rootHelpGroups = []helpGroup{
	{"Start and finish work", []string{"new", "init", "add-repo", "catch-up", "retire"}},
	{"Inspect and navigate", []string{"status", "open", "browse", "project", "docs", "checkouts", "host"}},
	{"Services", []string{"svc"}},
	{"Pull requests and review", []string{"pr", "review", "publish"}},
	{"Configuration and integrations", []string{"env", "secrets", "config", "mcp", "skills", "agent-env", "repo", "registry", "prompts", "harness", "customize", "eject", "openclaw"}},
	{"Maintenance and development", []string{"doctor", "upgrade", "release-notes", "conventions", "dev", "commands"}},
}

// rootShortcutOrder is the order of the root's "Shortcuts and aliases"
// section: the svc shortcuts in workflow order, then projects. Parser aliases
// follow them.
var rootShortcutOrder = []string{"up", "down", "restart", "logs", "projects"}

const (
	helpIndent      = 2  // before a command or flag name
	helpGap         = 2  // between the name column and its description
	helpMaxNameCol  = 22 // longer names put their description on the next line
	helpMinDescCol  = 28 // narrower than this, rows stack instead
	helpStackIndent = 6  // description indent in the stacked layout
	helpMinWidth    = 20
	helpDefaultCols = 80 // captured output without COLUMNS
)

func installHelp(root *cobra.Command) {
	root.SetHelpFunc(func(cmd *cobra.Command, _ []string) {
		out := cmd.OutOrStdout()
		_, _ = io.WriteString(out, renderHelp(cmd, helpStyleFor(out), true))
	})
	root.SetUsageFunc(func(cmd *cobra.Command) error {
		_, err := io.WriteString(cmd.OutOrStderr(), renderHelp(cmd, helpStyleFor(cmd.OutOrStderr()), false))
		return err
	})
}

// helpStyle is everything about the destination that changes the rendering.
type helpStyle struct {
	width int
	bold  bool
}

func helpStyleFor(w io.Writer) helpStyle {
	terminal, termWidth := false, 0
	if f, ok := w.(*os.File); ok && term.IsTerminal(f.Fd()) {
		terminal = true
		if n, _, err := term.GetSize(f.Fd()); err == nil {
			termWidth = n
		}
	}
	return helpStyleFrom(terminal, termWidth, os.Getenv)
}

// helpStyleFrom uses the terminal's width when help goes to one and its size
// is known. Captured output is deterministic: COLUMNS when set, else 80
// columns, and never styled. Headings are bold only on a terminal without
// NO_COLOR or TERM=dumb.
func helpStyleFrom(terminal bool, termWidth int, getenv func(string) string) helpStyle {
	style := helpStyle{width: helpDefaultCols}
	if n, err := strconv.Atoi(strings.TrimSpace(getenv("COLUMNS"))); err == nil && n > 0 {
		style.width = n
	}
	if terminal {
		if termWidth > 0 {
			style.width = termWidth
		}
		style.bold = getenv("NO_COLOR") == "" && getenv("TERM") != "dumb"
	}
	style.width = max(style.width, helpMinWidth)
	return style
}

type helpRow struct{ name, desc string }

type helpSection struct {
	title string
	rows  []helpRow
}

// renderHelp is a command's help page. With full false it leaves out the
// description, for usage after an error; everything else is the same.
func renderHelp(cmd *cobra.Command, style helpStyle, full bool) string {
	// As cobra does before it calls help; both are no-ops once done.
	cmd.InitDefaultHelpFlag()
	cmd.InitDefaultVersionFlag()
	var b strings.Builder
	heading := func(title string) {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		if style.bold {
			title = "\x1b[1m" + title + "\x1b[0m"
		}
		b.WriteString(title + ":\n")
	}
	if full {
		desc := strings.TrimSpace(cmd.Long)
		if desc == "" {
			desc = strings.TrimSpace(cmd.Short)
		}
		if desc != "" {
			b.WriteString(wrapText(desc, style.width))
		}
	}
	if cmd.Runnable() || cmd.HasAvailableSubCommands() {
		heading("Usage")
		if cmd.Runnable() {
			b.WriteString(wrapHanging(cmd.UseLine(), helpIndent, helpIndent+2, style.width))
		}
		if cmd.HasAvailableSubCommands() {
			b.WriteString(wrapHanging(cmd.CommandPath()+" [command]", helpIndent, helpIndent+2, style.width))
		}
	}
	if len(cmd.Aliases) > 0 {
		heading("Aliases")
		b.WriteString(wrapHanging(strings.Join(append([]string{cmd.Name()}, cmd.Aliases...), ", "), helpIndent, helpIndent, style.width))
	}
	if cmd.HasExample() {
		heading("Examples")
		b.WriteString(wrapText(strings.TrimRight(cmd.Example, "\n"), style.width))
	}
	sections := commandSections(cmd)
	flagSections := []helpSection{
		{"Flags", flagRows(cmd.LocalFlags())},
		{"Global flags", flagRows(cmd.InheritedFlags())},
	}
	// One name column per page keeps commands and flags aligned.
	var all []helpRow
	for _, s := range append(append([]helpSection{}, sections...), flagSections...) {
		all = append(all, s.rows...)
	}
	layout := rowLayoutFor(all, style.width)
	for _, s := range append(sections, flagSections...) {
		if len(s.rows) == 0 {
			continue
		}
		heading(s.title)
		for _, row := range s.rows {
			b.WriteString(layout.render(row))
		}
	}
	if cmd.HasAvailableSubCommands() {
		b.WriteString("\n")
		b.WriteString(wrapHanging(fmt.Sprintf("Use %q for more information about a command.", cmd.CommandPath()+" [command] --help"), 0, 0, style.width))
	}
	return b.String()
}

// commandSections lists a command's subcommands: by workflow at the root,
// in one Commands section below it, with shortcuts and parser aliases apart.
func commandSections(cmd *cobra.Command) []helpSection {
	visible := map[string]*cobra.Command{}
	var order []string
	for _, c := range cmd.Commands() {
		if !c.IsAvailableCommand() || c.Name() == "help" {
			continue
		}
		visible[c.Name()] = c
		order = append(order, c.Name())
	}
	row := func(c *cobra.Command) helpRow { return helpRow{c.Name(), c.Short} }
	placed := map[string]bool{}
	var sections []helpSection
	var shortcuts []helpRow
	shortcut := func(c *cobra.Command) {
		placed[c.Name()] = true
		shortcuts = append(shortcuts, helpRow{c.Name(), "Shortcut for " + c.Root().Name() + " " + c.Annotations[shortcutAnnotation]})
	}
	if !cmd.HasParent() {
		for _, g := range rootHelpGroups {
			s := helpSection{title: g.title}
			for _, name := range g.commands {
				if c, ok := visible[name]; ok && !placed[name] {
					placed[name] = true
					s.rows = append(s.rows, row(c))
				}
			}
			sections = append(sections, s)
		}
		for _, name := range rootShortcutOrder {
			if c, ok := visible[name]; ok && c.Annotations[shortcutAnnotation] != "" {
				shortcut(c)
			}
		}
	}
	rest := helpSection{title: "Commands"}
	if !cmd.HasParent() {
		rest.title = "Other commands"
	}
	for _, name := range order {
		c := visible[name]
		switch {
		case placed[name]:
		case c.Annotations[shortcutAnnotation] != "":
			shortcut(c)
		default:
			rest.rows = append(rest.rows, row(c))
		}
	}
	sections = append(sections, rest)
	for _, name := range order {
		c := visible[name]
		if len(c.Aliases) > 0 {
			shortcuts = append(shortcuts, helpRow{strings.Join(c.Aliases, ", "), "Aliases of " + strings.TrimPrefix(c.CommandPath(), c.Root().Name()+" ")})
		}
	}
	return append(sections, helpSection{"Shortcuts and aliases", shortcuts})
}

// flagRows mirrors pflag's own usage text (FlagUsages in pflag v1.0.9):
// shorthand, value name, optional value, usage, a non-zero default and a
// deprecation note. Hidden flags, which include deprecated ones marked with
// MarkDeprecated, stay out. TestHelpFlagRowsMatchPflagAcrossTree holds the
// two together.
func flagRows(flags *pflag.FlagSet) []helpRow {
	var rows []helpRow
	flags.VisitAll(func(f *pflag.Flag) {
		if f.Hidden {
			return
		}
		name := "    --" + f.Name
		if f.Shorthand != "" && f.ShorthandDeprecated == "" {
			name = "-" + f.Shorthand + ", --" + f.Name
		}
		varname, usage := pflag.UnquoteUsage(f)
		if varname != "" {
			name += " " + varname
		}
		if f.NoOptDefVal != "" {
			switch f.Value.Type() {
			case "string":
				name += `[="` + f.NoOptDefVal + `"]`
			case "bool", "boolfunc":
				if f.NoOptDefVal != "true" {
					name += "[=" + f.NoOptDefVal + "]"
				}
			case "count":
				if f.NoOptDefVal != "+1" {
					name += "[=" + f.NoOptDefVal + "]"
				}
			default:
				name += "[=" + f.NoOptDefVal + "]"
			}
		}
		if !zeroFlagDefault(f) {
			if f.Value.Type() == "string" {
				usage += fmt.Sprintf(" (default %q)", f.DefValue)
			} else {
				usage += fmt.Sprintf(" (default %s)", f.DefValue)
			}
		}
		if f.Deprecated != "" {
			usage += fmt.Sprintf(" (DEPRECATED: %s)", f.Deprecated)
		}
		rows = append(rows, helpRow{name, usage})
	})
	return rows
}

// shortcutFor marks cmd as a separate command that runs target, a command
// path below the root, so help lists it with the shortcuts.
func shortcutFor(cmd *cobra.Command, target string) *cobra.Command {
	if cmd.Annotations == nil {
		cmd.Annotations = map[string]string{}
	}
	cmd.Annotations[shortcutAnnotation] = target
	return cmd
}

// zeroFlagDefault is pflag's defaultIsZeroValue, which is unexported.
func zeroFlagDefault(f *pflag.Flag) bool {
	if b, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && b.IsBoolFlag() {
		return f.DefValue == "false" || f.DefValue == ""
	}
	switch f.Value.Type() {
	case "duration":
		return f.DefValue == "0" || f.DefValue == "0s"
	case "int", "int8", "int32", "int64", "uint", "uint8", "uint16", "uint32", "uint64", "count", "float32", "float64":
		return f.DefValue == "0"
	case "string":
		return f.DefValue == ""
	case "ip", "ipMask", "ipNet":
		return f.DefValue == "<nil>"
	case "intSlice", "stringSlice", "stringArray":
		return f.DefValue == "[]"
	}
	switch f.DefValue {
	case "false", "<nil>", "", "0":
		return true
	}
	return false
}

// rowLayout places a name and its description side by side when the
// description keeps a usable column, and stacks them otherwise.
type rowLayout struct {
	width, nameCol int
	stacked        bool
}

func rowLayoutFor(rows []helpRow, width int) rowLayout {
	nameCol := 0
	for _, r := range rows {
		if w := runewidth.StringWidth(r.name); w <= helpMaxNameCol {
			nameCol = max(nameCol, w)
		}
	}
	return rowLayout{width: width, nameCol: nameCol, stacked: width-helpIndent-nameCol-helpGap < helpMinDescCol}
}

func (l rowLayout) render(r helpRow) string {
	label := r.name
	if l.stacked {
		// The padding that aligns long flags under short ones has no column to
		// align with here.
		label = strings.TrimLeft(label, " ")
	}
	name := strings.Repeat(" ", helpIndent) + label + "\n"
	if helpIndent+runewidth.StringWidth(label) > l.width {
		name = wrapHanging(label, helpIndent, helpIndent+4, l.width)
	}
	if r.desc == "" {
		return name
	}
	if l.stacked {
		return name + wrapHanging(r.desc, helpStackIndent, helpStackIndent, l.width)
	}
	descCol := helpIndent + l.nameCol + helpGap
	if runewidth.StringWidth(r.name) > l.nameCol {
		return name + wrapHanging(r.desc, descCol, descCol, l.width)
	}
	lines := wrapWords(r.desc, l.width-descCol)
	var b strings.Builder
	for i, line := range lines {
		if i == 0 {
			pad := l.nameCol - runewidth.StringWidth(r.name)
			b.WriteString(strings.Repeat(" ", helpIndent) + r.name + strings.Repeat(" ", pad+helpGap) + line + "\n")
			continue
		}
		b.WriteString(strings.Repeat(" ", descCol) + line + "\n")
	}
	return b.String()
}

// wrapText fits a description to the width. Prose is reflowed: unindented
// lines and list items ("- ", "* ", "• ", at any indentation) form paragraphs, a
// list item continues under its text, and a line ending in ":" keeps its
// break. Other indented lines are examples, handled a block at a time by
// wrapExamples.
func wrapText(text string, width int) string {
	var b strings.Builder
	var prose, examples []string
	indent, hanging := 0, 0
	flush := func() {
		if len(prose) > 0 {
			b.WriteString(wrapHanging(strings.Join(prose, " "), indent, hanging, width))
			prose = nil
		}
		if len(examples) > 0 {
			b.WriteString(wrapExamples(examples, width))
			examples = nil
		}
	}
	for _, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		line = strings.TrimRight(line, " \t")
		trimmed := strings.TrimLeft(line, " \t")
		lead := runewidth.StringWidth(line[:len(line)-len(trimmed)])
		marker := listMarker(trimmed)
		switch {
		case trimmed == "":
			flush()
			b.WriteString("\n")
		case len(prose) > 0 && marker == "" && lead == hanging && hanging > indent:
			prose = append(prose, trimmed) // a list item's continuation
		case lead > 0 && marker == "":
			if len(prose) > 0 {
				flush()
			}
			examples = append(examples, line)
			continue
		default:
			if marker != "" || len(prose) == 0 {
				flush()
				indent, hanging = lead, lead+runewidth.StringWidth(marker)
			}
			prose = append(prose, trimmed)
		}
		if strings.HasSuffix(trimmed, ":") {
			flush()
		}
	}
	flush()
	return b.String()
}

func listMarker(line string) string {
	for _, marker := range []string{"- ", "* ", "• "} {
		if strings.HasPrefix(line, marker) {
			return marker
		}
	}
	return ""
}

// wrapExamples prints a block of example lines verbatim when all of them fit,
// so their columns stay aligned. Otherwise every line is stacked: the command
// at its own indentation, a comment after it on the next line, deeper.
func wrapExamples(lines []string, width int) string {
	var b strings.Builder
	fits := true
	for _, line := range lines {
		fits = fits && runewidth.StringWidth(line) <= width
	}
	for _, line := range lines {
		if fits {
			b.WriteString(line + "\n")
			continue
		}
		body := strings.TrimLeft(line, " \t")
		lead := runewidth.StringWidth(line[:len(line)-len(body)])
		command, comment := body, ""
		if i := strings.Index(body, "  "); i > 0 {
			command, comment = body[:i], strings.TrimSpace(body[i:])
		}
		b.WriteString(wrapHanging(command, lead, lead+4, width))
		if comment != "" {
			b.WriteString(wrapHanging(comment, lead+4, lead+4, width))
		}
	}
	return b.String()
}

// wrapHanging writes text from column first, continuing at column rest,
// within width; every line ends in a newline.
func wrapHanging(text string, first, rest, width int) string {
	var b strings.Builder
	for i, line := range wrapLines(text, width-first, width-rest) {
		indent := rest
		if i == 0 {
			indent = first
		}
		b.WriteString(strings.Repeat(" ", indent) + line + "\n")
	}
	return b.String()
}

// wrapWords breaks text at spaces into lines of at most width columns,
// measured in terminal cells. A word longer than a line is split rather than
// left to overflow; nothing is dropped.
func wrapWords(text string, width int) []string {
	return wrapLines(text, width, width)
}

// wrapLines is wrapWords with a first line of first columns and the others
// of rest columns.
func wrapLines(text string, first, rest int) []string {
	first, rest = max(first, 1), max(rest, 1)
	width := first
	var lines []string
	var line strings.Builder
	used := 0
	flush := func() {
		lines = append(lines, line.String())
		line.Reset()
		used = 0
		width = rest
	}
	for _, word := range wrapTokens(text, rest) {
		w := runewidth.StringWidth(word)
		if used > 0 && used+1+w > width {
			flush()
		}
		if used > 0 {
			line.WriteByte(' ')
			used++
		}
		// Only a word wider than a whole line gets here with used == 0.
		for used == 0 && w > width {
			head, tail := splitAtWidth(word, width)
			if head == "" { // a single cell wider than the line
				head, tail = splitAtWidth(word, runewidth.RuneWidth([]rune(word)[0]))
			}
			line.WriteString(head)
			used = runewidth.StringWidth(head)
			flush()
			word, w = tail, runewidth.StringWidth(tail)
		}
		line.WriteString(word)
		used += w
	}
	if used > 0 || len(lines) == 0 {
		flush()
	}
	return lines
}

// wrapTokens splits text into words, keeping a double-quoted phrase such as
// a quoted command in one piece when it fits on a line.
func wrapTokens(text string, width int) []string {
	words := strings.Fields(text)
	var tokens []string
	for i := 0; i < len(words); i++ {
		word := words[i]
		if strings.HasPrefix(word, "\"") && strings.Count(word, "\"") == 1 {
			for j := i + 1; j < len(words); j++ {
				if strings.Contains(words[j], "\"") {
					phrase := strings.Join(words[i:j+1], " ")
					if runewidth.StringWidth(phrase) <= width {
						word, i = phrase, j
					}
					break
				}
			}
		}
		tokens = append(tokens, word)
	}
	return tokens
}

func splitAtWidth(s string, width int) (string, string) {
	used := 0
	for i, r := range s {
		w := runewidth.RuneWidth(r)
		if used+w > width {
			return s[:i], s[i:]
		}
		used += w
	}
	return s, ""
}
