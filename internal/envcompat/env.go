// Package envcompat reads product settings during the wtc-to-taba transition.
package envcompat

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"taba.sh/taba/internal/branding"
)

type lookupFunc func(string) (string, bool)

type resolver struct {
	warned sync.Map
	warn   func(string)
}

var process = resolver{warn: func(message string) { fmt.Fprintln(os.Stderr, message) }}

// legacy says whether old spellings are read at all. It starts from
// SwitchName and is settled once by the first collection the process opens
// (see SettleLegacy), so every later read agrees.
var legacy = struct {
	sync.Mutex
	on      bool
	settled bool
}{on: defaultLegacy()}

func defaultLegacy() bool {
	on, ok := ParseSwitch(os.Getenv(SwitchName))
	return !ok || on
}

// SwitchName is the per-collection override of the harness's compat setting.
const SwitchName = "TABA_WTC_COMPAT" // taba:allow-wtc: compat switch, goes in 0.3

// ParseSwitch reads on/off, true/false, yes/no and 1/0. ok is false for an
// empty or unrecognised value.
func ParseSwitch(value string) (on, ok bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "on", "true", "yes", "1":
		return true, true
	case "off", "false", "no", "0":
		return false, true
	}
	return false, false
}

// SettleLegacy fixes whether this process reads old spellings. Only the
// first call counts: a sweep opening other collections afterwards does not
// change how the process reads its own environment.
func SettleLegacy(on bool) {
	legacy.Lock()
	defer legacy.Unlock()
	if !legacy.settled {
		legacy.on, legacy.settled = on, true
	}
}

// Legacy reports whether old spellings are read.
func Legacy() bool {
	legacy.Lock()
	defer legacy.Unlock()
	return legacy.on
}

// Getenv accepts either spelling of a product setting. Other environment
// variables, including internal test and development controls, keep their names.
func Getenv(name string) string {
	value, _ := LookupEnv(name)
	return value
}

// LookupEnv distinguishes an explicit empty value from an unset setting.
func LookupEnv(name string) (string, bool) {
	return Lookup(name, os.LookupEnv)
}

// Lookup applies the same precedence to a single source, such as a settings
// file. Callers retain control of precedence between environment and file.
func Lookup(name string, lookup lookupFunc) (string, bool) {
	return process.lookup(name, lookup)
}

func (r *resolver) lookup(name string, lookup lookupFunc) (string, bool) {
	suffix := name
	if strings.HasPrefix(name, "WTC_") {
		suffix = strings.TrimPrefix(name, "WTC_")
	} else if strings.HasPrefix(name, "TABA_") {
		suffix = strings.TrimPrefix(name, "TABA_")
	}
	if suffix == name || suffix == "" || strings.HasPrefix(suffix, "TEST_") || strings.HasPrefix(suffix, "DEV_") {
		return lookup(name)
	}
	current, legacyName := "TABA_"+suffix, "WTC_"+suffix
	value, set := lookup(current)
	if !Legacy() {
		return value, set
	}
	old, oldSet := lookup(legacyName)
	if !set {
		return old, oldSet
	}
	if oldSet && value != old {
		if _, warned := r.warned.LoadOrStore(suffix, true); !warned {
			r.warn(fmt.Sprintf(branding.Text("{{command}}: %s and %s differ; using %s"), current, legacyName, current))
		}
	}
	return value, true
}

// Assignments reads literal KEY=value settings, with optional export and
// matching outer quotes. It never evaluates shell expressions or commands.
// The last assignment of each spelling wins, independent of prefix precedence.
func Assignments(data []byte) map[string]string {
	values := make(map[string]string)
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimPrefix(strings.TrimSpace(line), "export ")
		key, value, found := strings.Cut(line, "=")
		if !found {
			continue
		}
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if len(value) >= 2 && (value[0] == '\'' && value[len(value)-1] == '\'' || value[0] == '"' && value[len(value)-1] == '"') {
			value = value[1 : len(value)-1]
		}
		values[key] = value
	}
	return values
}

// Both returns a generated setting under its legacy WTC_ name and its TABA_
// name, legacy first; with legacy off, only the TABA_ name. Generated environments and child processes carry both
// spellings with one value: readers prefer TABA_, so a stale TABA_ value
// inherited from another collection must never outlive a fresh WTC_ one.
func Both(legacyName, value string) []string {
	return BothFor(Legacy(), legacyName, value)
}

// BothFor is Both for a collection whose setting may differ from this
// process's, such as one rendered by a sweep.
func BothFor(on bool, legacyName, value string) []string {
	if !strings.HasPrefix(legacyName, "WTC_") {
		panic("envcompat.Both: " + legacyName + " is not a WTC_ setting")
	}
	current := "TABA_" + strings.TrimPrefix(legacyName, "WTC_") + "=" + value // taba:allow-wtc: compat switch, goes in 0.3
	if !on {
		return []string{current}
	}
	return []string{legacyName + "=" + value, current}
}

// LookupMap reads settings previously parsed by Assignments.
func LookupMap(name string, values map[string]string) (string, bool) {
	return Lookup(name, func(key string) (string, bool) { value, ok := values[key]; return value, ok })
}
