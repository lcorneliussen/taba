package main

import (
	"testing"

	"taba.sh/taba/internal/envcompat"
	"taba.sh/taba/internal/testenv"
)

// The network guard is the package's fixture: its cleanup fails the run when
// a real forge client was launched (#471).
func TestMain(m *testing.M) { testenv.Main(m, networkGuardFixture, settleLegacyOn) }

// settleLegacyOn fixes this test process on the old names, so a fixture
// that turns it off cannot change how later tests read the environment.
func settleLegacyOn() (cleanup func() error) {
	envcompat.SettleLegacy(true)
	return func() error { return nil }
}
