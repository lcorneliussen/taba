package taba

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
	"taba.sh/taba/internal/branding"
)

var refreshShells = "unset " + strings.Join(rootAliases, " ")

func (p *PromotePlan) RefreshHint() string {
	if !slices.ContainsFunc(p.roots, func(old string) bool { return !sameCanonicalPath(old, p.roots[0]) }) {
		return ""
	}
	return refreshShells + " — in every shell opened before the promotion, which still names an old secrets root, or open a new shell"
}

func checkInheritedRoots(roots []string) error {
	first := ""
	for _, name := range rootAliases {
		value := os.Getenv(name)
		if value == "" {
			continue
		}
		if !filepath.IsAbs(value) || !slices.ContainsFunc(roots, func(root string) bool { return sameCanonicalPath(value, root) }) {
			return fmt.Errorf("this shell sets %s to %s, the secrets root of no collection in this promotion; run `%s` and try again", name, value, refreshShells)
		}
		if first != "" && !sameCanonicalPath(value, os.Getenv(first)) {
			return fmt.Errorf("this shell sets %s to %s and %s to %s, which name different secrets roots; run `%s` and try again", first, os.Getenv(first), name, value, refreshShells)
		}
		first = name
	}
	return nil
}

func journalRoots(root string, j *promoteJournal) []string {
	roots := slices.Clone(j.Roots)
	if len(roots) == 0 {
		roots = olderJournalRoots(root, j)
	}
	if j.Layout == string(PromoteParent) {
		for _, name := range joinableCollections(root) {
			collection := filepath.Join(root, name)
			if sameCanonicalPath(collection, j.Source) {
				continue
			}
			if scope, err := (ReceivingContext{Collection: collection}).resolveEnvironment(false, false); err == nil {
				roots = append(roots, scope.Root)
			}
		}
	}
	return roots
}

func olderJournalRoots(root string, j *promoteJournal) []string {
	if j.OldSecrets != "" {
		return []string{filepath.Join(root, ".config"), j.OldSecrets}
	}
	config := filepath.Join(root, ".taba", "config")
	projectSecrets := filepath.Join(root, ".config")
	for _, dir := range []string{config, filepath.Join(j.Source, j.Config), filepath.Join(j.collection(root), j.Config), filepath.Join(root, promoteStaging, "tree", j.Config)} {
		if !fileExists(dir) {
			continue
		}
		path, err := configInput(dir)
		if err != nil {
			break
		}
		var cfg struct {
			Secrets SecretPolicy `toml:"secrets"`
		}
		if _, err := toml.DecodeFile(path, &cfg); err != nil || cfg.Secrets.Root == "" {
			break
		}
		selected := cfg.Secrets.Root
		if !filepath.IsAbs(selected) {
			selected = filepath.Join(config, selected)
		}
		if withinPath(root, selected) || cfg.Secrets.AllowExternal {
			projectSecrets = selected
		}
		break
	}
	return []string{projectSecrets}
}

type partialPromotionError struct {
	before, after string
	cause         error
}

func (e *partialPromotionError) Error() string {
	return e.before + strings.ReplaceAll(e.cause.Error(), "; no files changed", "") + e.after
}

func (e *partialPromotionError) Unwrap() error { return e.cause }

func stoppedPromotion(p *PromotePlan, err error) error {
	if _, journalErr := readPromoteJournal(p.Root); journalErr != nil {
		return err
	}
	return &partialPromotionError{
		before: fmt.Sprintf("the promotion to the project at %s stopped partway: ", p.Root),
		after:  fmt.Sprintf("; what is done is kept, and `%s init --promote` at %s completes it", branding.Name(), p.Root),
		cause:  err,
	}
}

func stoppedJoins(p *PromotePlan, err error) error {
	after := ""
	if len(joinableCollections(p.Root)) > 0 {
		after = fmt.Sprintf("; to complete it, run `%s` and then `%s init --join` at %s", refreshShells, branding.Name(), p.Root)
	}
	return &partialPromotionError{
		before: fmt.Sprintf("the project at %s is set up with %s, but not every ad-hoc collection beside it joined: ", p.Root, p.Name),
		after:  after,
		cause:  err,
	}
}
