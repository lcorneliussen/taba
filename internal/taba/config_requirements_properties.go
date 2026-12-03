package taba

import (
	"bufio"
	"bytes"
	"io"
	"regexp"
	"strconv"
	"strings"
)

// A Java properties example (`local.properties.example`) describes the actual
// file named by dropping `.example`. It is an ordinary example file with no
// taba-specific syntax; requirements follow from its values. A key whose value
// is a `<…>` placeholder or empty has to be filled in and is required; a
// placeholder key is treated as a secret. A key with any other value documents
// a default and is optional. The one comment that carries meaning starts with
// the word `optional` (`# optional`, `! Optional: …`); in the comment block
// right above a key it makes that key optional as well.

// propertiesOptional matches a comment line that starts with the word
// "optional", such as `# optional` or `# Optional: only for release builds`.
var propertiesOptional = regexp.MustCompile(`(?i)^[#!]\s*optional\b`)

type propertiesEntry struct {
	line    int
	comment string // trimmed comment text, or "" for an assignment or blank line
	blank   bool   // an empty line, which ends a comment block
	key     string
	value   string
}

// parsePropertiesLines splits Java properties text into logical entries: blank
// lines, whole-line `#`/`!` comments, and key/value assignments with
// continuation lines joined and escapes decoded. Errors carry only a line and fixed code.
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
				entries = append(entries, propertiesEntry{line: line, blank: true})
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
	optional := false
	index := map[string]int{}
	for _, e := range entries {
		switch {
		case e.blank:
			optional = false
			continue
		case e.comment != "":
			if propertiesOptional.MatchString(e.comment) {
				optional = true
			}
			continue
		}
		marked := optional
		optional = false
		// An ordinary example may list keys outside the matchable name set;
		// they are skipped rather than rejected.
		if !requirementPropertiesKey.MatchString(e.key) {
			continue
		}
		req := ConfigRequirement{Name: e.key, Kind: "config", Required: "optional", Scope: "project", Example: "nonsecret-default"}
		delete(result.placeholders, e.key)
		if propertiesPlaceholder(e.value) {
			req.Kind, req.Example = "secret", "placeholder"
			result.placeholders[e.key] = e.value
		}
		if req.Example == "placeholder" || e.value == "" {
			req.Required = "required"
		}
		if marked {
			req.Required = "optional"
		}
		// A repeated key takes its last value, as in java.util.Properties.
		if i, ok := index[e.key]; ok {
			result.Requirements[i] = req
			continue
		}
		index[e.key] = len(result.Requirements)
		result.Requirements = append(result.Requirements, req)
		if len(result.Requirements) > requirementMaxKeys {
			return fail(e.line, "too-many-requirements")
		}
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
		if e.key == "" || !requirementPropertiesKey.MatchString(e.key) {
			continue
		}
		result[e.key] = e.value
		if len(result) > requirementMaxKeys {
			return nil, &RequirementError{e.line, "too-many-inputs"}
		}
	}
	return result, nil
}
