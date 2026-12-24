// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package spend

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"strings"
	"testing"
)

func TestSessionOutcomesCSVOptionalBOM(t *testing.T) {
	key := []byte("csv-bom-test-key")
	for name, body := range map[string]string{
		"plain":          "session_id,outcome\none,accepted\n",
		"reversed":       "outcome,session_id\naccepted,one\n",
		"quoted-crlf":    "\"session_id\",\"outcome\"\r\n\"one\",\"accepted\"\r\n",
		"blank-lines":    "\n\nsession_id,outcome\n\none,accepted\n",
		"no-final-eol":   "session_id,outcome\none,accepted",
		"literal-id-bom": "session_id,outcome\n\ufeffone,accepted\n",
	} {
		for encoding, prefix := range map[string]string{"plain": "", "bom": "\ufeff"} {
			t.Run(name+"/"+encoding, func(t *testing.T) {
				raw := prefix + body
				labels, err := readSessionOutcomeLabels(writeOutcomeCSV(t, raw), key)
				if err != nil {
					t.Fatal(err)
				}
				id := "one"
				if name == "literal-id-bom" {
					id = "\ufeffone"
				}
				if len(labels.values) != 1 || labels.values[sessionOutcomeID(key, id)] != outcomeAccepted {
					t.Fatal("optional file-start BOM changed decoded labels")
				}
				if labels.digest != sha256.Sum256([]byte(raw)) {
					t.Fatal("digest must include every original byte, including the BOM")
				}
			})
		}
	}
	for name, body := range map[string]string{
		"bom-only":         "\ufeff",
		"double-bom":       "\ufeff\ufeffsession_id,outcome\none,accepted\n",
		"after-blank-line": "\n\ufeffsession_id,outcome\none,accepted\n",
		"second-column":    "session_id,\ufeffoutcome\none,accepted\n",
		"partial-bom":      "\xef\xbbsession_id,outcome\none,accepted\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := readSessionOutcomeLabels(writeOutcomeCSV(t, body), key); err == nil {
				t.Fatal("invalid BOM placement or encoding accepted")
			}
		})
	}
}

func TestSessionOutcomesCSVBOMBothSources(t *testing.T) {
	for _, source := range []string{"litellm", "agentgateway"} {
		t.Run(source, func(t *testing.T) {
			opts := outcomeOptions(t, source, "\ufeffsession_id,outcome\none,accepted\n")
			path := writeRows(t, []map[string]string{outcomeRow("request", "one", "2026-09-02T12:00:00Z", "1", "model")})
			report, err := ReviewSessionOutcomes(path, opts)
			if err != nil {
				t.Fatal(err)
			}
			if len(report.Windows) != 1 || report.UnmatchedOutcomes != 0 || report.Outcomes != 1 {
				t.Fatal("BOM outcomes did not join the spend export", report)
			}
			cohort := report.Windows[0].Cohort
			if cohort.EligibleSessions != 1 || cohort.AcceptedSessions != 1 {
				t.Fatal(cohort)
			}
			outcomeMoney(t, cohort.CostPerAcceptedSessionUSD, "1")
		})
	}
}

func TestSessionOutcomesCSVBOMByteBudget(t *testing.T) {
	body := "\ufeffsession_id,outcome\none,accepted\n"
	for _, extra := range []string{"", "\n"} {
		budget := &spendByteBudget{r: strings.NewReader(body + extra), left: int64(len(body))}
		err := parseSessionOutcomeCSV(bufio.NewReader(budget), make(map[[32]byte]sessionOutcome), []byte("key"))
		if extra == "" && err != nil {
			t.Fatal("exact byte budget refused BOM input", err)
		}
		if extra != "" && !errors.Is(err, errSessionOutcomesSize) {
			t.Fatal("BOM bytes were not charged to the input budget", err)
		}
	}
}

func TestSessionOutcomesCSVBOMExactRevalidation(t *testing.T) {
	for _, source := range []string{"litellm", "agentgateway"} {
		for name, prefix := range map[string]string{"remove-bom": "\ufeff", "add-bom": "\n\n\n"} {
			t.Run(source+"/"+name, func(t *testing.T) {
				body := "session_id,outcome\none,accepted\n"
				opts := outcomeOptions(t, source, prefix+body)
				opts, periods, err := sessionOutcomePeriods(opts)
				if err != nil {
					t.Fatal(err)
				}
				path := writeRows(t, []map[string]string{outcomeRow("request", "one", "2026-09-02T12:00:00Z", "1", "model")})
				key := []byte("csv-exact-revalidation-key")
				input, err := collectSessionOutcomeInput(path, opts, key, periods)
				if err != nil {
					t.Fatal(err)
				}
				if err := input.validate(path, opts.OutcomesPath, key); err != nil {
					t.Fatal(err)
				}
				replacement := "\ufeff"
				if prefix == replacement {
					replacement = "\n\n\n"
				}
				if err := os.WriteFile(opts.OutcomesPath, []byte(replacement+body), 0600); err != nil {
					t.Fatal(err)
				}
				before := input.labels.info
				if err := os.Chtimes(opts.OutcomesPath, before.ModTime(), before.ModTime()); err != nil {
					t.Fatal(err)
				}
				labels, err := readSessionOutcomeLabels(opts.OutcomesPath, key)
				if err != nil {
					t.Fatal(err)
				}
				if !sameSessionOutcomeFile(before, labels.info) || !maps.Equal(input.labels.values, labels.values) {
					t.Fatal("regression must isolate a raw-byte change, not metadata or decoded labels")
				}
				if err := input.validate(path, opts.OutcomesPath, key); !errors.Is(err, errSessionOutcomesChanged) {
					t.Fatal("changed raw CSV passed exact revalidation", err)
				}
				if input.verified {
					t.Fatal("changed raw CSV retained verified state")
				}
			})
		}
	}
}

func TestSessionOutcomesCSVRejectsIDEdgeWhitespacePrivately(t *testing.T) {
	const canary = "PRIVATE_WHITESPACE_SESSION_CANARY"
	const message = "outcomes session_id must not have leading or trailing whitespace; remove it from the outcomes CSV"
	for name, id := range map[string]string{
		"leading-space":   " " + canary,
		"trailing-space":  canary + " ",
		"old-literal-id":  " A ",
		"leading-tab":     "\t" + canary,
		"trailing-tab":    canary + "\t",
		"leading-newline": "\n" + canary,
		"trailing-crlf":   canary + "\r\n",
		"leading-nbsp":    "\u00a0" + canary,
		"trailing-emsp":   canary + "\u2003",
		"only-whitespace": " \t\u00a0",
	} {
		for _, source := range []string{"litellm", "agentgateway"} {
			for order, reversed := range map[string]bool{"id-first": false, "outcome-first": true} {
				t.Run(name+"/"+source+"/"+order, func(t *testing.T) {
					header, record := []string{"session_id", "outcome"}, []string{id, "accepted"}
					if reversed {
						header, record = []string{"outcome", "session_id"}, []string{"accepted", id}
					}
					var body bytes.Buffer
					writer := csv.NewWriter(&body)
					if err := writer.WriteAll([][]string{header, record}); err != nil {
						t.Fatal(err)
					}
					opts := outcomeOptions(t, source, body.String())
					path := writeRows(t, []map[string]string{outcomeRow("request", canary, "2026-09-02T12:00:00Z", "1", "model")})
					report, err := ReviewSessionOutcomes(path, opts)
					if !errors.Is(err, errSessionOutcomesIDSpace) || err.Error() != message {
						t.Fatal("edge-whitespace ID needs a clear static error", err)
					}
					encoded, marshalErr := json.Marshal(struct {
						Report SessionOutcomeReport
						Error  string
					}{report, err.Error()})
					if marshalErr != nil {
						t.Fatal(marshalErr)
					}
					if strings.Contains(string(encoded), canary) || report.Schema != "" || len(report.Windows) != 0 {
						t.Fatal("invalid ID leaked or produced a partial report")
					}
				})
			}
		}
	}
}
