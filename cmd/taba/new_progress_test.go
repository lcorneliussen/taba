package main

import (
	"bytes"
	"testing"

	"taba.sh/taba/internal/taba"
)

func TestNewProgressReachesTheCreation(t *testing.T) {
	opt := taba.NewOptions{Slug: "example"}
	ran := 0
	result, err := withNewProgress(&opt, true, func() (taba.NewResult, error) {
		if opt.Progress == nil {
			t.Fatal("creation got no progress callback")
		}
		opt.Progress("checking out example")
		opt.Progress("")
		ran++
		return taba.NewResult{Collection: "example"}, nil
	})
	if err != nil || result.Collection != "example" || ran != 1 {
		t.Fatalf("withNewProgress changed the creation: %+v %v (ran %d)", result, err, ran)
	}
}

func TestAddRepoQuestionHidesTheProgressLine(t *testing.T) {
	var out bytes.Buffer
	clock := newProgressClock()
	p := newProgress(&out, progressMode{spinner: true}, "registering widget", clock.now)
	clock.advance(progressShowAfter)
	p.tick()
	if out.Len() == 0 {
		t.Fatal("the line was not drawn")
	}
	ask := askBesideProgress(p, func(repo, suggested string) (string, error) {
		// What the question sees on the terminal: the line erased.
		if got := out.String(); !bytes.HasSuffix([]byte(got), []byte(progressClearLine)) {
			t.Fatalf("the line was still drawn when the question was asked: %q", got)
		}
		out.Reset()
		p.tick()
		if out.Len() != 0 {
			t.Fatalf("the spinner drew over the question: %q", out.String())
		}
		return "develop", nil
	})
	answer, err := ask("widget", "main")
	if err != nil || answer != "develop" {
		t.Fatalf("answer changed: %q %v", answer, err)
	}
	out.Reset()
	p.tick()
	if got := out.String(); got != progressClearLine+progressFrames[2]+" registering widget" {
		t.Fatalf("the line did not come back after the question: %q", got)
	}
	p.Stop()
}
