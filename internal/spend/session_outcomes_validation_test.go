// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package spend

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSessionOutcomesStrictCSVAndPrivateErrors(t *testing.T) {
	canary := "PRIVATE_OUTCOME_SESSION_CANARY"
	cases := map[string]string{
		"empty":             "",
		"wrong-header":      "session_id,PRIVATE_COLUMN_CANARY\n",
		"duplicate-header":  "session_id,session_id\n",
		"third-column":      "session_id,outcome,attempt\n",
		"short-record":      "session_id,outcome\n" + canary + "\n",
		"long-record":       "session_id,outcome\n" + canary + ",accepted,extra\n",
		"empty-id":          "session_id,outcome\n,accepted\n",
		"unknown-label":     "session_id,outcome\n" + canary + ",PRIVATE_LABEL_CANARY\n",
		"empty-label":       "session_id,outcome\n" + canary + ",\n",
		"conflicting":       "session_id,outcome\n" + canary + ",accepted\n" + canary + ",rejected\n",
		"quoted-malformed":  "session_id,outcome\n\"" + canary + ",accepted\n",
		"invalid-utf8":      "session_id,outcome\n" + canary + "\xff,accepted\n",
		"oversize-field":    "session_id,outcome\n" + strings.Repeat("x", MaxFieldBytes+1) + ",accepted\n",
		"oversize-row":      "session_id,outcome\n\"" + strings.Repeat("x", MaxRowBytes) + "\",accepted\n",
		"whitespace-record": "session_id,outcome\n \n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			opts := outcomeOptions(t, "litellm", body)
			path := writeRows(t, []map[string]string{outcomeRow("REQUEST_CANARY", canary, "2026-09-02T12:00:00Z", "1", "MODEL_CANARY")})
			report, err := ReviewSessionOutcomes(path, opts)
			if err == nil {
				t.Fatal("invalid outcomes accepted")
			}
			encoded, marshalErr := json.Marshal(struct {
				Report SessionOutcomeReport
				Error  string
			}{report, err.Error()})
			if marshalErr != nil {
				t.Fatal(marshalErr)
			}
			if strings.Contains(string(encoded), "CANARY") {
				t.Fatalf("raw field leaked: %s", encoded)
			}
		})
	}
}

func TestSessionOutcomesLiteralIDsAndDuplicateCoalescing(t *testing.T) {
	key := []byte("test-only-outcome-key")
	body := "outcome,session_id\naccepted,\"A B\"\naccepted,\"A B\"\nrejected,A\naccepted,a\naccepted,\"comma,line\nidentity\"\n"
	labels, err := readSessionOutcomeLabels(writeOutcomeCSV(t, body), key)
	if err != nil {
		t.Fatal(err)
	}
	if len(labels.values) != 4 {
		t.Fatal(len(labels.values))
	}
	if labels.values[requestDigest(key, "session-budget/session\x00A B")] != outcomeAccepted {
		t.Fatal("literal ID changed")
	}
	if labels.values[sessionOutcomeID(key, "A")] != outcomeRejected {
		t.Fatal("case normalization")
	}
	if labels.values[sessionOutcomeID(key, "a")] != outcomeAccepted {
		t.Fatal("case-distinct ID lost")
	}
	if labels.values[sessionOutcomeID(key, "comma,line\nidentity")] != outcomeAccepted {
		t.Fatal("CSV decoding")
	}
}

func TestSessionOutcomesSuccessJSONIsPrivate(t *testing.T) {
	opts := outcomeOptions(t, "agentgateway", "session_id,outcome\nSESSION_CANARY,accepted\nOUTCOME_ONLY_CANARY,rejected\n")
	opts.ShowHashes = true
	row := outcomeRow("REQUEST_CANARY", "SESSION_CANARY", "2026-09-02T12:00:00Z", "1", "MODEL_CANARY")
	row["user"], row["request_tags"] = "USER_CANARY", "TAGS_CANARY"
	report, err := ReviewSessionOutcomes(writeRows(t, []map[string]string{row}), opts)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "CANARY") {
		t.Fatalf("raw identity in output: %s", encoded)
	}
	if report.UnmatchedOutcomes != 1 || report.Outcomes != 2 {
		t.Fatal(report)
	}
}

func TestSessionOutcomesRequireRegularNoFollowInput(t *testing.T) {
	key := []byte("test-key")
	path := writeOutcomeCSV(t, "session_id,outcome\n")
	link := filepath.Join(t.TempDir(), "private-link.csv")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{link, filepath.Dir(link), filepath.Join(t.TempDir(), "absent.csv")} {
		if _, err := readSessionOutcomeLabels(name, key); !errors.Is(err, errSessionOutcomesFile) {
			t.Fatal(err)
		}
	}
}

func TestSessionOutcomesByteAndRowLimits(t *testing.T) {
	key := []byte("test-key")
	path := writeOutcomeCSV(t, "session_id,outcome\n")
	file, err := os.OpenFile(path, os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(MaxSessionOutcomeBytes + 1); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := readSessionOutcomeLabels(path, key); !errors.Is(err, errSessionOutcomesSize) {
		t.Fatal(err)
	}
	labels := make(map[[32]byte]sessionOutcome)
	body := "session_id,outcome\n" + strings.Repeat("same,accepted\n", MaxSessionOutcomeRows)
	if err := parseSessionOutcomeCSV(bufio.NewReader(strings.NewReader(body)), labels, key); err != nil {
		t.Fatal(err)
	}
	if len(labels) != 1 {
		t.Fatal("identical labels did not coalesce")
	}
	err = parseSessionOutcomeCSV(bufio.NewReader(strings.NewReader(body+"same,accepted\n")), labels, key)
	if !errors.Is(err, errSessionOutcomesRows) {
		t.Fatalf("row limit silently truncated: %v", err)
	}
}

func TestSessionOutcomesStreamingByteBound(t *testing.T) {
	body := "session_id,outcome\none,accepted\n"
	exact := &spendByteBudget{r: strings.NewReader(body), left: int64(len(body))}
	if err := parseSessionOutcomeCSV(bufio.NewReader(exact), make(map[[32]byte]sessionOutcome), []byte("key")); err != nil {
		t.Fatal(err)
	}
	budget := &spendByteBudget{r: strings.NewReader(body + "\n"), left: int64(len(body))}
	err := parseSessionOutcomeCSV(bufio.NewReader(budget), make(map[[32]byte]sessionOutcome), []byte("key"))
	if !errors.Is(err, errSessionOutcomesSize) {
		t.Fatal(err)
	}
}

func TestSessionOutcomesStableInputValidation(t *testing.T) {
	for _, kind := range []string{"source", "outcomes", "source-identity", "outcomes-identity"} {
		t.Run(kind, func(t *testing.T) {
			opts := outcomeOptions(t, "agentgateway", "session_id,outcome\none,accepted\n")
			opts, periods, err := sessionOutcomePeriods(opts)
			if err != nil {
				t.Fatal(err)
			}
			row := outcomeRow("request", "one", "2026-09-02T12:00:00Z", "1", "model")
			path := writeRows(t, []map[string]string{row})
			key := []byte("fixed-key-for-mutation-test")
			input, err := collectSessionOutcomeInput(path, opts, key, periods)
			if err != nil {
				t.Fatal(err)
			}
			if err := input.validate(path, opts.OutcomesPath, key); err != nil {
				t.Fatal(err)
			}
			mutateOutcomeInput(t, kind, path, opts.OutcomesPath)
			if err := input.validate(path, opts.OutcomesPath, key); err == nil {
				t.Fatal("mutated input accepted")
			}
		})
	}
}

func mutateOutcomeInput(t *testing.T, kind, source, outcomes string) {
	t.Helper()
	path := source
	if strings.HasPrefix(kind, "outcomes") {
		path = outcomes
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasSuffix(kind, "identity") {
		if err := os.Rename(path, path+".old"); err != nil {
			t.Fatal(err)
		}
	} else if kind == "source" {
		body = []byte(strings.Replace(string(body), `"spend":"1"`, `"spend":"2"`, 1))
	} else {
		body = []byte(strings.Replace(string(body), "accepted", "rejected", 1))
	}
	if err := os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestSessionOutcomesUniqueRequestsAndPrivateSourceErrors(t *testing.T) {
	cases := []struct{ name, field, value string }{
		{"duplicate", "request_id", "REQUEST_CANARY"},
		{"empty", "request_id", ""},
		{"start", "startTime", "TIME_CANARY"},
		{"end", "endTime", "TIME_CANARY"},
		{"reversed", "endTime", "2026-09-01T12:00:00Z"},
		{"future", "endTime", "2026-10-02T12:00:00Z"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			opts := outcomeOptions(t, "litellm", "session_id,outcome\nSESSION_CANARY,accepted\n")
			rows := []map[string]string{
				outcomeRow("REQUEST_CANARY", "SESSION_CANARY", "2026-09-02T12:00:00Z", "1", "MODEL_CANARY"),
				outcomeRow("second", "SESSION_CANARY", "2026-09-02T13:00:00Z", "1", "MODEL_CANARY"),
			}
			rows[1][test.field] = test.value
			_, err := ReviewSessionOutcomes(writeRows(t, rows), opts)
			if err == nil || strings.Contains(err.Error(), "CANARY") {
				t.Fatalf("unsafe or absent error: %v", err)
			}
		})
	}
}

func TestSessionOutcomesNamedCardinalityBounds(t *testing.T) {
	input := &sessionOutcomeInput{models: make(map[[32]byte]int), states: make(map[[32]byte]*sessionOutcomeState)}
	state := &sessionOutcomeState{}
	for index := range MaxModels {
		if err := input.addModel(state, fmt.Sprint(index), []byte("key")); err != nil {
			t.Fatal(err)
		}
	}
	if err := input.addModel(state, "overflow", []byte("key")); err == nil {
		t.Fatal("model bound ignored")
	}
	for index := range MaxSessions {
		var id [32]byte
		binary.LittleEndian.PutUint64(id[:], uint64(index))
		input.states[id] = state
	}
	labels := make(map[[32]byte]sessionOutcome, MaxSessions)
	for id := range input.states {
		labels[id] = outcomeAccepted
	}
	if err := storeSessionOutcome([]string{"new-session", "accepted"}, []string{"session_id", "outcome"}, labels, []byte("key")); !errors.Is(err, errSessionOutcomesRows) {
		t.Fatal("outcomes session bound ignored", err)
	}
	row := Row{Values: outcomeRow("request", "new-session", "2026-09-02T12:00:00Z", "1", "model")}
	opts := SessionOutcomeOptions{Now: time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)}
	if err := input.add(row, opts, []byte("key")); err == nil {
		t.Fatal("session bound ignored")
	}
}

func TestSessionOutcomesDuplicateRequestsIncludeContext(t *testing.T) {
	opts := outcomeOptions(t, "agentgateway", "session_id,outcome\none,accepted\n")
	rows := []map[string]string{
		outcomeRow("same-request", "context", "2026-09-01T12:00:00Z", "1", "model"),
		outcomeRow("same-request", "one", "2026-09-02T12:00:00Z", "1", "model"),
	}
	if _, err := ReviewSessionOutcomes(writeRows(t, rows), opts); err == nil {
		t.Fatal("context request duplicate ignored")
	}
}

func TestSessionOutcomesEmptyAndUnownedWindowsHaveNoRatio(t *testing.T) {
	opts := outcomeOptions(t, "litellm", "session_id,outcome\none,accepted\n")
	rows := []map[string]string{outcomeRow("request", "one", "2026-09-01T12:00:00Z", "1", "model")}
	report, err := ReviewSessionOutcomes(writeRows(t, rows), opts)
	if err != nil {
		t.Fatal(err)
	}
	window := report.Windows[0]
	if window.Coverage.Sessions != 0 || window.Cohort.RecordedSpendUSD != nil || window.Cohort.CostPerAcceptedSessionUSD != nil {
		t.Fatal(window)
	}
	if report.UnmatchedOutcomes != 0 || window.Models == nil {
		t.Fatal(report)
	}
	if _, err := ReviewSessionOutcomes(writeRows(t, []map[string]string{}), opts); err == nil {
		t.Fatal("empty source accepted")
	}
}

func TestSessionOutcomesRatioPrecisionAndCounterBounds(t *testing.T) {
	for _, test := range []struct {
		spend    string
		accepted uint64
		want     string
	}{
		{"1", 3, "0.333333333333"}, {"0.3", 2, "0.15"}, {"0", 7, "0"},
		{"0.000000000000001", 3, "0.000000000000000333333333333"},
	} {
		amount, valid := costValue(test.spend)
		if !valid {
			t.Fatal(test.spend)
		}
		if got := sessionOutcomeRatioText(amount, test.accepted); got != test.want {
			t.Fatalf("ratio %s != %s", got, test.want)
		}
	}
	var state sessionOutcomeState
	if err := state.addRetry(fmt.Sprint(uint64(math.MaxInt64)), "agentgateway"); err != nil {
		t.Fatal(err)
	}
	if err := state.addRetry("1", "agentgateway"); err == nil {
		t.Fatal("retry overflow ignored")
	}
	total := uint64(math.MaxInt64)
	target := SessionOutcomeRetryCoverage{RecordedRetries: &total}
	one := uint64(1)
	if err := mergeSessionOutcomeRetries(&target, SessionOutcomeRetryCoverage{RecordedRetries: &one}); err == nil {
		t.Fatal("aggregate overflow ignored")
	}
}

func TestSessionOutcomesExplicitPeriodValidation(t *testing.T) {
	base := SessionOutcomeOptions{Source: "litellm", OutcomesPath: "unused.csv", Period: "2026-09-02", Now: time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)}
	cases := []struct {
		name   string
		change func(*SessionOutcomeOptions)
	}{
		{"source", func(opts *SessionOutcomeOptions) { opts.Source = "SOURCE_CANARY" }},
		{"outcomes", func(opts *SessionOutcomeOptions) { opts.OutcomesPath = "" }},
		{"no-period", func(opts *SessionOutcomeOptions) { opts.Period = "" }},
		{"invalid", func(opts *SessionOutcomeOptions) { opts.Period = "PERIOD_CANARY" }},
		{"future", func(opts *SessionOutcomeOptions) { opts.Period = "2026-10-02" }},
		{"mixed", func(opts *SessionOutcomeOptions) { opts.BeforePeriod = "2026-09-01" }},
		{"missing-pair", func(opts *SessionOutcomeOptions) { opts.Period = ""; opts.BeforePeriod = "2026-09-01" }},
		{"overlap", func(opts *SessionOutcomeOptions) {
			opts.Period = ""
			opts.BeforePeriod = "2026-09-02"
			opts.AfterPeriod = "2026-09-02"
		}},
		{"unequal", func(opts *SessionOutcomeOptions) {
			opts.Period = ""
			opts.BeforePeriod = "2026-09-02"
			opts.AfterPeriod = "2026-09-03T00:00:00Z/2026-09-03T12:00:00Z"
		}},
		{"boundary-small", func(opts *SessionOutcomeOptions) { opts.BoundaryWindow = time.Nanosecond }},
		{"boundary-large", func(opts *SessionOutcomeOptions) { opts.BoundaryWindow = 366 * 24 * time.Hour }},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			opts := base
			test.change(&opts)
			if _, _, err := sessionOutcomePeriods(opts); err == nil || strings.Contains(err.Error(), "CANARY") {
				t.Fatal(err)
			}
		})
	}
	for _, source := range []string{"litellm", "agentgateway"} {
		base.Source = source
		if _, periods, err := sessionOutcomePeriods(base); err != nil || len(periods) != 1 {
			t.Fatal(periods, err)
		}
	}
}
