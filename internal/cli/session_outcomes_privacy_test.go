// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package cli

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestSessionOutcomeCLIRawOutcomeErrorsArePrivate(t *testing.T) {
	cases := []struct {
		name string
		data []byte
	}{
		{"unknown-outcome", []byte("session_id,outcome\n" +
			sessionOutcomeCanaries[0] + "," + sessionOutcomeCanaries[1] + "\n")},
		{"conflict", []byte("session_id,outcome\n" + sessionOutcomeCanaries[0] +
			",accepted\n" + sessionOutcomeCanaries[0] + ",rejected\n")},
		{"extra-column", []byte("session_id,outcome,prompt\n" +
			sessionOutcomeCanaries[0] + ",accepted," + sessionOutcomeCanaries[2] + "\n")},
		{"duplicate-column", []byte("session_id,outcome,outcome\n" + sessionOutcomeCanaries[0] + ",accepted,rejected\n")},
		{"wrong-column", []byte(sessionOutcomeCanaries[0] + ",outcome\n" + sessionOutcomeCanaries[3] + ",accepted\n")},
		{"malformed-csv", []byte("session_id,outcome\n\"" + sessionOutcomeCanaries[2] + ",accepted\n")},
		{"oversize-id", []byte("session_id,outcome\n" + strings.Repeat(sessionOutcomeCanaries[3], 400) + ",accepted\n")},
		{"invalid-utf8", []byte("session_id,outcome\n" + sessionOutcomeCanaries[0] + "\xff,accepted\n")},
		{"missing-id", []byte("session_id,outcome\n,accepted\n")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path, outcomes, _, _ := sessionOutcomeCLIFixture(t)
			if err := os.WriteFile(outcomes, tc.data, 0600); err != nil {
				t.Fatal(err)
			}
			assertSessionOutcomeCLIInputRefused(t, path, outcomes)
		})
	}
}

func assertSessionOutcomeCLIInputRefused(t *testing.T, path, outcomes string) {
	t.Helper()
	for _, source := range []string{"litellm", "agentgateway"} {
		for _, format := range []string{"text", "json"} {
			for _, hashes := range []bool{false, true} {
				var out, errout bytes.Buffer
				code := Run(sessionOutcomeCLIArgs(source, path, outcomes, format, false, hashes), &out, &errout)
				if code != 1 || out.Len() != 0 || errout.Len() == 0 {
					t.Fatalf("partial output or no refusal: source=%s format=%s hashes=%v exit=%d", source, format, hashes, code)
				}
				assertSessionOutcomeCLIPrivacy(t, out.String()+errout.String(), path, outcomes)
			}
		}
	}
}

func TestSessionOutcomeCLIFileFailuresArePrivate(t *testing.T) {
	for _, kind := range []string{
		"missing-outcomes", "missing-spend", "symlink-outcomes", "oversize-outcomes", "late-spend-error", "missing-secret",
	} {
		t.Run(kind, func(t *testing.T) {
			path, outcomes, rows, _ := sessionOutcomeCLIFixture(t)
			switch kind {
			case "missing-outcomes":
				if err := os.Remove(outcomes); err != nil {
					t.Fatal(err)
				}
			case "missing-spend":
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			case "symlink-outcomes":
				link := outcomes + "-link.csv"
				if err := os.Symlink(outcomes, link); err != nil {
					t.Fatal(err)
				}
				outcomes = link
			case "oversize-outcomes":
				if err := os.Truncate(outcomes, (32<<20)+1); err != nil {
					t.Fatal(err)
				}
			case "late-spend-error":
				rows[len(rows)-1]["startTime"] = sessionOutcomeCanaries[2]
				writeSessionOutcomeRows(t, path, rows)
			case "missing-secret":
				t.Setenv("SESSION_OUTCOME_CLI_MISSING_SECRET", "")
				for _, source := range []string{"litellm", "agentgateway"} {
					for _, format := range []string{"text", "json"} {
						args := sessionOutcomeCLIArgs(source, path, outcomes, format, false, true)
						args = append(args, "--hash-secret-env=SESSION_OUTCOME_CLI_MISSING_SECRET")
						var out, errout bytes.Buffer
						if code := Run(args, &out, &errout); code != 1 || out.Len() != 0 {
							t.Fatal("missing secret was not refused privately")
						}
						assertSessionOutcomeCLIPrivacy(t, out.String()+errout.String(), path, outcomes)
					}
				}
				return
			}
			assertSessionOutcomeCLIInputRefused(t, path, outcomes)
		})
	}
}

func TestSessionOutcomeCLIOutputFailuresArePrivate(t *testing.T) {
	path, outcomes, _, _ := sessionOutcomeCLIFixture(t)
	for _, format := range []string{"text", "json"} {
		args := sessionOutcomeCLIArgs("agentgateway", path, outcomes, format, false, true)
		var errout bytes.Buffer
		if code := Run(args, failedWriter{}, &errout); code != 1 || strings.Contains(errout.String(), "SENTINEL") {
			t.Fatal("output error leaked underlying writer details")
		}
		errout.Reset()
		if code := Run(args, diagnosisShortWriter{}, &errout); code != 1 {
			t.Fatal("short output write not detected")
		}
	}
	var errout bytes.Buffer
	args := []string{"investigate", "--session-outcomes=x", "--help"}
	if code := Run(args, failedWriter{}, &errout); code != 1 || strings.Contains(errout.String(), "SENTINEL") {
		t.Fatal("help output error not private")
	}
	errout.Reset()
	if code := Run(args, diagnosisShortWriter{}, &errout); code != 1 {
		t.Fatal("short help output write not detected")
	}
}
