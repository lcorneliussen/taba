package taba

import (
	"bufio"
	"bytes"
	"io"
	"sort"
	"strings"
)

// RequirementInput is an already authorized source snapshot. The filesystem
// adapter must establish ownership before opening it. Values never enter the
// returned inventory; callers must not log this input.
type RequirementInput struct {
	Source         RequirementSource
	Values         map[string]string
	State          string // inspected, missing, or unverified
	Provenance     string
	EffectiveScope string
}
type RequirementItem struct {
	Target        string                `json:"target"`
	Repository    string                `json:"repository,omitempty"`
	Declaration   string                `json:"declaration,omitempty"`
	DeclaredScope string                `json:"declared_scope,omitempty"`
	Provenance    string                `json:"provenance,omitempty"`
	Name          string                `json:"name"`
	Kind          string                `json:"kind"`
	Purpose       string                `json:"purpose,omitempty"`
	Affects       string                `json:"affects,omitempty"`
	Scope         string                `json:"scope,omitempty"`
	Source        string                `json:"source,omitempty"`
	Applicability string                `json:"applicability"`
	State         string                `json:"state"`
	Required      string                `json:"required,omitempty"`
	Hint          string                `json:"hint,omitempty"`
	Doc           string                `json:"doc,omitempty"`
	Condition     *RequirementCondition `json:"condition,omitempty"`
}

// ParseRequirementInput rejects malformed inputs as a whole. Errors disclose
// only a line and fixed code.
func ParseRequirementInput(r io.Reader) (map[string]string, error) {
	data, err := io.ReadAll(io.LimitReader(r, requirementMaxBytes+1))
	if err != nil {
		return nil, &RequirementError{0, "unreadable-input"}
	}
	if len(data) > requirementMaxBytes {
		return nil, &RequirementError{0, "input-too-large"}
	}
	result := map[string]string{}
	scan := bufio.NewScanner(bytes.NewReader(data))
	scan.Buffer(make([]byte, 1024), requirementMaxLine)
	line := 0
	for scan.Scan() {
		line++
		s := strings.TrimSpace(scan.Text())
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		k, v, ok := requirementAssignment(s)
		if !ok {
			return nil, &RequirementError{line, "malformed-input"}
		}
		if _, exists := result[k]; exists {
			return nil, &RequirementError{line, "duplicate-input-key"}
		}
		result[k] = v
		if len(result) > requirementMaxKeys {
			return nil, &RequirementError{line, "too-many-inputs"}
		}
	}
	if scan.Err() != nil {
		return nil, &RequirementError{line + 1, "input-line-too-large"}
	}
	return result, nil
}

type requirementValue struct{ value, source, scope, state, provenance string }

// ConfigRequirementsInventory evaluates ordered authorized snapshots. Files
// follow the canonical source order: last wins, even when empty, except that a
// fallback source is read only when the previous one is missing, so it never
// overrides a present file. Only owned process names participate. env must be
// supplied by an explicit opt-in adapter. A nil map means the process source
// was not inspected.
// fileStates contains presence-only observations for declared file paths.
func ConfigRequirementsInventory(schema RequirementSchema, inputs []RequirementInput, env map[string]string, fileStates map[string]string) []RequirementItem {
	effective := map[string]requirementValue{}
	declared := map[string]ConfigRequirement{}
	for _, req := range schema.Requirements {
		if req.File == "" {
			declared[req.Name] = req
		}
	}
	unknown := map[string]RequirementItem{}
	unresolved := false
	processUninspected := false
	for _, source := range schema.Sources.Files {
		var input *RequirementInput
		for i := range inputs {
			if inputs[i].Source == source {
				if input != nil {
					input = nil
					break
				}
				input = &inputs[i]
			}
		}
		if input == nil || input.State != "missing" && input.State != "inspected" {
			unresolved = true
			for k, v := range effective {
				v.state = "unverified"
				effective[k] = v
			}
			continue
		}
		if input.State == "missing" {
			continue
		}
		for key, value := range input.Values {
			if !requirementKeyName(source.Format, key) {
				unresolved = true
				continue
			}
			scope := source.Scope
			if input.EffectiveScope != "" {
				scope = input.EffectiveScope
			}
			effective[key] = requirementValue{value, source.Path, scope, "present", input.Provenance}
			// A properties file is shared with its tool, so it is not an owned key
			// namespace: only the keys its example lists are reported.
			if _, ok := declared[key]; !ok && source.Format != "properties" {
				unknown[key] = RequirementItem{Target: "key", Kind: "unknown", Provenance: input.Provenance, Name: key, Source: source.Path, Scope: scope, Applicability: "unknown", State: "undocumented"}
			}
		}
	}
	owns := func(key string) bool {
		for _, n := range schema.Sources.EnvNames {
			if key == n {
				return true
			}
		}
		for _, p := range schema.Sources.EnvPrefixes {
			if strings.HasPrefix(key, p) {
				return true
			}
		}
		return false
	}
	if len(schema.Sources.EnvNames)+len(schema.Sources.EnvPrefixes) > 0 {
		if env == nil {
			processUninspected = true
			for k, v := range effective {
				if owns(k) {
					v.state = "unverified"
					effective[k] = v
				}
			}
		} else {
			for k, v := range env {
				if !owns(k) || !requirementName.MatchString(k) {
					continue
				}
				effective[k] = requirementValue{v, "process", "process", "present", "explicit-process-input"}
				if _, ok := declared[k]; !ok {
					unknown[k] = RequirementItem{Target: "key", Kind: "unknown", Provenance: "explicit-process-input", Name: k, Source: "process", Scope: "process", Applicability: "unknown", State: "undocumented"}
				}
			}
		}
	}
	result := make([]RequirementItem, 0, len(declared)+len(unknown))
	for _, r := range schema.Requirements {
		item := RequirementItem{Target: "key", Name: r.Name, Kind: r.Kind, Purpose: r.Purpose, Affects: r.Affects, Scope: r.Scope, Required: r.Required, Hint: r.Hint, Doc: r.Doc, Condition: r.When, Applicability: "applicable"}
		item.DeclaredScope = r.Scope
		if r.When != nil {
			v, ok := effective[r.When.Key]
			if !ok || v.state == "unverified" || !requirementChoice(declared[r.When.Key], v.value) {
				item.Applicability = "unknown"
			} else if v.value != r.When.Equals {
				item.Applicability = "inapplicable"
			}
		}
		v, exists := effective[r.Name]
		if r.File != "" {
			item.Target = "file"
			item.State = fileStates[r.File]
			if item.State != "present" && item.State != "missing" {
				item.State = "unverified"
			}
			item.Source = r.File
		} else if exists {
			item.Source = v.source
			item.Provenance = v.provenance
			item.Scope = v.scope
			item.State = v.state
			if item.State == "present" {
				if v.value == "" {
					item.State = "empty"
				} else if p, ok := schema.placeholders[r.Name]; ok && p == v.value {
					item.State = "placeholder"
				} else if len(r.Choices) > 0 && !requirementChoice(r, v.value) {
					item.State = "malformed"
				}
			}
		} else if unresolved || processUninspected && owns(r.Name) {
			item.State = "unverified"
		} else {
			item.State = "missing"
			// Both sources of a properties example share one repository-relative
			// path: name the file that lacks the key, not which copy was read.
			if len(schema.Sources.Files) > 0 && schema.Sources.Files[0].Format == "properties" {
				item.Source = schema.Sources.Files[0].Path
			}
		}
		if item.Applicability == "inapplicable" {
			item.State = "not-required"
		} else if item.Applicability == "unknown" {
			item.State = "unverified"
		}
		result = append(result, item)
	}
	for _, item := range unknown {
		result = append(result, item)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Name == result[j].Name {
			return result[i].Target < result[j].Target
		}
		return result[i].Name < result[j].Name
	})
	return result
}
