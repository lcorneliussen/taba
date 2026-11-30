package wtc

import (
	"bufio"
	"bytes"
	"io"
	"strconv"
	"strings"
)

// A Java properties example (`local.properties.example`) describes the actual
// file named by dropping `.example`. Every key it lists is required; a `<…>`
// value is a placeholder and makes the key a secret. A `# taba:` comment before
// a key changes that default: `optional`, `config`, or both.

type propertiesEntry struct {
	line    int
	comment string // trimmed comment text, or "" for an assignment
	key     string
	value   string
}

// parsePropertiesLines splits Java properties text into logical entries:
// whole-line `#`/`!` comments and key/value assignments with continuation
// lines joined and escapes decoded. Errors carry only a line and fixed code.
func parsePropertiesLines(data []byte, malformed string) ([]propertiesEntry, *RequirementError) {
	scan := bufio.NewScanner(bytes.NewReader(data))
	scan.Buffer(make([]byte, 1024), requirementMaxLine)
	var entries []propertiesEntry
	var logical strings.Builder
	start, line := 0, 0
	continuing := false
	flush := func() *RequirementError {
		key, value, ok := propertiesAssignment(logical.String())
		logical.Reset()
		if !ok {
			return &RequirementError{start, malformed}
		}
		entries = append(entries, propertiesEntry{line: start, key: key, value: value})
		return nil
	}
	for scan.Scan() {
		line++
		s := strings.TrimLeft(scan.Text(), " \t\f")
		if !continuing {
			if s == "" {
				continue
			}
			if s[0] == '#' || s[0] == '!' {
				entries = append(entries, propertiesEntry{line: line, comment: strings.TrimSpace(s)})
				continue
			}
			start = line
		}
		trailing := len(s) - len(strings.TrimRight(s, `\`))
		continuing = trailing%2 == 1
		if continuing {
			s = s[:len(s)-1]
		}
		logical.WriteString(s)
		if !continuing {
			if err := flush(); err != nil {
				return nil, err
			}
		}
	}
	if scan.Err() != nil {
		return nil, &RequirementError{line + 1, "line-too-large"}
	}
	if continuing {
		if err := flush(); err != nil {
			return nil, err
		}
	}
	return entries, nil
}

// propertiesAssignment splits one logical line the way java.util.Properties
// does: the key ends at the first unescaped `=`, `:` or whitespace.
func propertiesAssignment(s string) (string, string, bool) {
	end := len(s)
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' {
			i++
			continue
		}
		if s[i] == '=' || s[i] == ':' || s[i] == ' ' || s[i] == '\t' || s[i] == '\f' {
			end = i
			break
		}
	}
	rest := strings.TrimLeft(s[end:], " \t\f")
	if rest != "" && (rest[0] == '=' || rest[0] == ':') {
		rest = strings.TrimLeft(rest[1:], " \t\f")
	}
	key, ok := propertiesUnescape(s[:end])
	if !ok || key == "" {
		return "", "", false
	}
	value, ok := propertiesUnescape(rest)
	if !ok || strings.ContainsRune(value, 0) {
		return "", "", false
	}
	return key, value, true
}

func propertiesUnescape(s string) (string, bool) {
	if !strings.Contains(s, `\`) {
		return s, true
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			b.WriteByte(s[i])
			continue
		}
		i++
		if i == len(s) {
			break
		}
		switch s[i] {
		case 't':
			b.WriteByte('\t')
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 'f':
			b.WriteByte('\f')
		case 'u':
			if i+5 > len(s) {
				return "", false
			}
			r, err := strconv.ParseUint(s[i+1:i+5], 16, 32)
			if err != nil {
				return "", false
			}
			b.WriteRune(rune(r))
			i += 4
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String(), true
}

func propertiesPlaceholder(v string) bool {
	return len(v) > 2 && strings.HasPrefix(v, "<") && strings.HasSuffix(v, ">")
}

func parsePropertiesRequirements(actual string, r io.Reader) (RequirementSchema, error) {
	fail := func(line int, code string) (RequirementSchema, error) {
		return RequirementSchema{}, &RequirementError{line, code}
	}
	data, err := io.ReadAll(io.LimitReader(r, requirementMaxBytes+1))
	if err != nil {
		return fail(0, "unreadable-example")
	}
	if len(data) > requirementMaxBytes {
		return fail(0, "example-too-large")
	}
	entries, perr := parsePropertiesLines(data, "malformed-example-assignment")
	if perr != nil {
		if perr.Code == "line-too-large" {
			perr.Code = "example-line-too-large"
		}
		return RequirementSchema{}, perr
	}
	result := RequirementSchema{placeholders: map[string]string{}}
	// The control root is where secrets link provides the file from; the
	// worktree copy is a fallback, read only when the control-root file is
	// missing.
	result.Sources.Files = []RequirementSource{
		{Path: actual, Scope: "project", Format: "properties"},
		{Path: actual, Scope: "collection", Format: "properties", fallback: true},
	}
	header := false
	var pending map[string]bool
	pendingLine := 0
	names := map[string]bool{}
	last := 0
	for _, e := range entries {
		last = e.line
		if e.comment != "" {
			if e.comment == "# taba:requirements v1" {
				if header || len(names) > 0 {
					return fail(e.line, "duplicate-or-misplaced-header")
				}
				header = true
				continue
			}
			if !strings.HasPrefix(e.comment, "# taba:") {
				continue
			}
			if !header {
				return fail(e.line, "missing-version-header")
			}
			if !strings.HasPrefix(e.comment, "# taba: ") || pending != nil {
				return fail(e.line, "unknown-annotation")
			}
			pending = map[string]bool{}
			pendingLine = e.line
			for _, token := range strings.FieldsFunc(strings.TrimPrefix(e.comment, "# taba: "), func(r rune) bool { return r == ' ' || r == ',' }) {
				if token != "optional" && token != "config" || pending[token] {
					return fail(e.line, "unknown-annotation")
				}
				pending[token] = true
			}
			if len(pending) == 0 {
				return fail(e.line, "unknown-annotation")
			}
			continue
		}
		if !header {
			return fail(e.line, "missing-version-header")
		}
		if !requirementPropertiesKey.MatchString(e.key) {
			return fail(e.line, "malformed-example-assignment")
		}
		if names[e.key] {
			return fail(e.line, "contradictory-declaration")
		}
		req := ConfigRequirement{Name: e.key, Kind: "config", Required: "required", Scope: "project", Example: "nonsecret-default"}
		if propertiesPlaceholder(e.value) {
			req.Kind, req.Example = "secret", "placeholder"
			result.placeholders[e.key] = e.value
		}
		if pending["config"] {
			req.Kind = "config"
		}
		if pending["optional"] {
			req.Required = "optional"
		}
		pending = nil
		names[e.key] = true
		result.Requirements = append(result.Requirements, req)
		if len(names) > requirementMaxKeys {
			return fail(e.line, "too-many-requirements")
		}
	}
	if pending != nil {
		return fail(pendingLine, "incomplete-schema")
	}
	if !header || len(names) == 0 {
		return fail(last, "incomplete-schema")
	}
	return result, nil
}

// ParsePropertiesInput reads an actual Java properties file. Later keys
// replace earlier ones, as in java.util.Properties. Keys outside the
// declarable name set cannot match a declaration and are dropped. Values never
// appear in errors.
func ParsePropertiesInput(r io.Reader) (map[string]string, error) {
	data, err := io.ReadAll(io.LimitReader(r, requirementMaxBytes+1))
	if err != nil {
		return nil, &RequirementError{0, "unreadable-input"}
	}
	if len(data) > requirementMaxBytes {
		return nil, &RequirementError{0, "input-too-large"}
	}
	entries, perr := parsePropertiesLines(data, "malformed-input")
	if perr != nil {
		if perr.Code == "line-too-large" {
			perr.Code = "input-line-too-large"
		}
		return nil, perr
	}
	result := map[string]string{}
	for _, e := range entries {
		if e.comment != "" || !requirementPropertiesKey.MatchString(e.key) {
			continue
		}
		result[e.key] = e.value
		if len(result) > requirementMaxKeys {
			return nil, &RequirementError{e.line, "too-many-inputs"}
		}
	}
	return result, nil
}
