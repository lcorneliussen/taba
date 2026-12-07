package main

import (
	"context"
	"testing"
	"time"

	"taba.sh/taba/internal/envcompat"
	"taba.sh/taba/internal/testenv"
)

// The network guard is the package's fixture: its cleanup fails the run when
// a real forge client was launched (#471).
func TestMain(m *testing.M) {
	testenv.Main(m, networkGuardFixture, settleLegacyOn, shortSettlePause, removeTestBinaries)
}

// settleLegacyOn fixes this test process on the old names, so a fixture
// that turns it off cannot change how later tests read the environment.
func settleLegacyOn() (cleanup func() error) {
	envcompat.SettleLegacy(true)
	return func() error { return nil }
}

// testSettlePause is the pause between settle samples in tests. Fake
// terminals answer at once, so the production second only adds wall time;
// the settle still needs three consecutive idle samples (#658).
const testSettlePause = 5 * time.Millisecond

// shortSettlePause paces open's settle samples at testSettlePause. A test
// that counts samples replaces it with countSettleSleeps.
func shortSettlePause() (cleanup func() error) {
	previous := openSettlePause
	openSettlePause = func(ctx context.Context) error {
		timer := time.NewTimer(testSettlePause)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	}
	return func() error { openSettlePause = previous; return nil }
}
