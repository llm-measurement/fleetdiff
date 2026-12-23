// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package spend

import (
	"errors"
	"os"
	"testing"
)

type outcomeStabilityFixture struct {
	input *sessionOutcomeInput
	opts  SessionOutcomeOptions
	path  string
	key   []byte
}

func newOutcomeStabilityFixture(t *testing.T, source string) outcomeStabilityFixture {
	t.Helper()
	opts := outcomeOptions(t, source, "session_id,outcome\none,accepted\n")
	opts, periods, err := sessionOutcomePeriods(opts)
	if err != nil {
		t.Fatal(err)
	}
	path := writeRows(t, []map[string]string{outcomeRow("request", "one", "2026-09-02T12:00:00Z", "1", "model")})
	key := []byte("fixed-stability-fixture-key")
	input, err := collectSessionOutcomeInput(path, opts, key, periods)
	if err != nil {
		t.Fatal(err)
	}
	return outcomeStabilityFixture{input: input, opts: opts, path: path, key: key}
}

func assertUnverifiedOutcomeReport(t *testing.T, fixture outcomeStabilityFixture) {
	t.Helper()
	report, err := fixture.input.report(fixture.opts, "test")
	if err == nil || report.Schema != "" || len(report.Windows) != 0 {
		t.Fatal("unverified input returned a report", report, err)
	}
}

func assertVerifiedOutcomeReport(t *testing.T, fixture outcomeStabilityFixture) {
	t.Helper()
	report, err := fixture.input.report(fixture.opts, "test")
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Windows) != 1 {
		t.Fatal(report)
	}
	metrics := report.Windows[0].Cohort
	if metrics.EligibleSessions != 1 || metrics.AcceptedSessions != 1 {
		t.Fatal(metrics)
	}
	outcomeMoney(t, metrics.CostPerAcceptedSessionUSD, "1")
}

func TestSessionOutcomesVerifiedLifecycleBothSources(t *testing.T) {
	for _, source := range []string{"litellm", "agentgateway"} {
		for _, kind := range []string{"source", "outcomes", "source-identity", "outcomes-identity"} {
			t.Run(source+"/"+kind, func(t *testing.T) {
				fixture := newOutcomeStabilityFixture(t, source)
				assertUnverifiedOutcomeReport(t, fixture)
				if err := fixture.input.validate(fixture.path, fixture.opts.OutcomesPath, fixture.key); err != nil {
					t.Fatal(err)
				}
				assertVerifiedOutcomeReport(t, fixture)
				mutateOutcomeInput(t, kind, fixture.path, fixture.opts.OutcomesPath)
				if err := fixture.input.validate(fixture.path, fixture.opts.OutcomesPath, fixture.key); err == nil {
					t.Fatal("changed file passed revalidation")
				}
				assertUnverifiedOutcomeReport(t, fixture)
			})
		}
	}
}

func TestSessionOutcomesReplayDigestWithRestoredMetadata(t *testing.T) {
	for _, source := range []string{"litellm", "agentgateway"} {
		for _, kind := range []string{"source", "outcomes"} {
			t.Run(source+"/"+kind, func(t *testing.T) {
				fixture := newOutcomeStabilityFixture(t, source)
				if err := fixture.input.validate(fixture.path, fixture.opts.OutcomesPath, fixture.key); err != nil {
					t.Fatal(err)
				}
				assertVerifiedOutcomeReport(t, fixture)
				changed, want := fixture.path, errSessionSourceChanged
				if kind == "outcomes" {
					changed, want = fixture.opts.OutcomesPath, errSessionOutcomesChanged
				}
				rewriteOutcomeKeepingMetadata(t, fixture, changed, kind)
				err := fixture.input.validate(fixture.path, fixture.opts.OutcomesPath, fixture.key)
				if !errors.Is(err, want) {
					t.Fatalf("content replay error = %v, want %v", err, want)
				}
				assertUnverifiedOutcomeReport(t, fixture)
			})
		}
	}
}

func rewriteOutcomeKeepingMetadata(t *testing.T, fixture outcomeStabilityFixture, path, kind string) {
	t.Helper()
	before, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	mutateOutcomeInput(t, kind, fixture.path, fixture.opts.OutcomesPath)
	if err := os.Chtimes(path, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	after, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !sameSessionOutcomeFile(before, after) {
		t.Fatal("test mutation changed file identity, length or mtime; digest comparison is not isolated")
	}
}
