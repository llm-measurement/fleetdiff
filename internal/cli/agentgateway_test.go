// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/llm-measurement/fleetdiff/internal/exportdata"
)

func TestGatewayCLIComposition(t *testing.T) {
	for name, args := range map[string][]string{
		"periods":        {"investigate", "--agentgateway-db", "--before-period", "2026-10-07", "--after-period", "2026-10-08"},
		"session-groups": {"investigate", "--agentgateway-db", "--before-period", "2026-10-07", "--after-period", "2026-10-08", "--group-by", "session"},
		"sqlite":         {"investigate", "--agentgateway-db", "--agentgateway-sqlite", "PRIVATE_DB", "--before-period", "2026-10-07", "--after-period", "2026-10-08", "--group-by", "team"},
		"sessions":       {"investigate", "--agentgateway-sqlite", "PRIVATE_DB", "--period", "2026-10-07", "--session-budget-usd", "1"},
		"routing":        {"investigate", "--agentgateway-db", "--before-period", "2026-10-07", "--after-period", "2026-10-08", "--routing-audit"},
		"what-if":        {"what-if", "--agentgateway-db", "--period", "2026-10-07", "--from", "claude-sonnet-5-5", "--to", "gpt-6.1-sol", "--fraction", "0.5"},
	} {
		for _, format := range []string{"text", "json"} {
			t.Run(name+"/"+format, func(t *testing.T) {
				var got exportdata.Options
				calls := 0
				code, out, errs := databaseRun(append(append([]string{}, args...), "--format", format), func(ctx context.Context, o exportdata.Options) (exportdata.Result, error) {
					got = o
					calls++
					body := databaseSparseRows(t, o)
					if name == "session-groups" {
						body = []byte(strings.ReplaceAll(string(body), "SENTINEL_KEY", ""))
					}
					return databaseFixture(t, o, body, nil), nil
				})
				if code != 0 || errs != "" || calls != 1 {
					t.Fatalf("code=%d calls=%d errors=%s output=%s", code, calls, errs, out)
				}
				if got.Source != "agentgateway" || !got.Routing || (name == "sqlite" || name == "sessions") && got.SQLitePath != "PRIVATE_DB" {
					t.Fatalf("wrong profile: %+v", got)
				}
				if strings.Contains(out, "SENTINEL_") || strings.Contains(out, "litellm") || strings.Contains(out, "LiteLLM") {
					t.Fatalf("identity/source leaked: %s", out)
				}
				if strings.Contains(out, "session identities are scoped to their API key") {
					t.Fatal("gateway report claimed an unavailable API-key namespace")
				}
				if format == "json" {
					var report map[string]any
					if err := json.Unmarshal([]byte(out), &report); err != nil || report["source_metadata"] == nil {
						t.Fatalf("source metadata absent: %v", err)
					}
					if name == "session-groups" {
						before := report["before"].(map[string]any)
						quality := before["quality"].(map[string]any)
						if quality["missing_group_identity"].(float64) != 0 {
							t.Fatal("session namespace incorrectly needs an API key")
						}
					}
				} else if !strings.Contains(out, gatewayCostBasis) {
					t.Fatal("gateway-recorded float not labeled")
				}
				if _, err := os.Stat(got.Directory); !os.IsNotExist(err) {
					t.Fatal("temporary export not cleaned")
				}
			})
		}
	}
}

func TestGatewayJSONPreservesLargeRecordedIntegers(t *testing.T) {
	const amount = uint64(9007199254740993)
	args := []string{"investigate", "--agentgateway-db", "--before-period", "2026-10-07", "--after-period", "2026-10-08", "--format", "json"}
	code, out, errs := databaseRun(args, func(_ context.Context, o exportdata.Options) (exportdata.Result, error) {
		body := strings.ReplaceAll(string(databaseSparseRows(t, o)), ",100,20,120,", ",9007199254740993,0,9007199254740993,")
		return databaseFixture(t, o, []byte(body), nil), nil
	})
	if code != 0 || errs != "" {
		t.Fatalf("large integer report failed: %d %s", code, errs)
	}
	var report struct {
		Before struct {
			Tokens uint64 `json:"recorded_tokens"`
			Spend  string `json:"recorded_spend_usd"`
		} `json:"before"`
	}
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatal(err)
	}
	if report.Before.Tokens != amount || report.Before.Spend != "0.001" {
		t.Fatalf("number re-encoding changed exact values: %+v", report.Before)
	}
}

func TestGatewayLocalProjectionAndExport(t *testing.T) {
	parent := t.TempDir()
	fixture := filepath.Join(parent, "spend.csv")
	o := exportdata.Options{}
	o.Start = time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	o.End = o.Start.AddDate(0, 0, 14)
	if err := os.WriteFile(fixture, databaseSparseRows(t, o), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"investigate", "--agentgateway-spend", fixture, "--before-period", "2026-10-01T00:00:00Z/2026-10-08T00:00:00Z", "--after-period", "2026-10-08T00:00:00Z/2026-10-15T00:00:00Z", "--format", "json"}
	code, out, errs := databaseRun(args, nil)
	if code != 0 || errs != "" || !strings.Contains(out, "agentgateway-request-logs/v1") {
		t.Fatalf("offline canonical input: %d %s %s", code, errs, out)
	}
	code, out, errs = databaseRun([]string{"export", "agentgateway", "--out", filepath.Join(parent, "new"), "--agentgateway-sqlite", "PRIVATE_DB"}, func(_ context.Context, o exportdata.Options) (exportdata.Result, error) {
		if o.Source != "agentgateway" || o.SQLitePath != "PRIVATE_DB" {
			t.Fatalf("wrong export profile: %+v", o)
		}
		return exportdata.Result{Rows: 5}, nil
	})
	if code != 0 || errs != "" || !strings.Contains(out, "Exported 5") {
		t.Fatalf("export: %d %s %s", code, errs, out)
	}
}

func TestGatewayCLIFailuresNeverLeakOrExport(t *testing.T) {
	for _, args := range [][]string{
		{"investigate", "--agentgateway-db", "--litellm-spend", "PRIVATE_INPUT"},
		{"investigate", "--agentgateway-db", "--agentgateway-spend", "PRIVATE_INPUT"},
		{"investigate", "--agentgateway-db", "--daily"},
		{"investigate", "--agentgateway-db", "--provider-daily-counts", "PRIVATE_INPUT"},
		{"investigate", "--agentgateway-db", "--provider-model-map", "PRIVATE_INPUT"},
		{"investigate", "--agentgateway-db", "--provider-counts-contract", "PRIVATE_INPUT"},
		{"investigate", "--agentgateway-db", "--group-by", "key"},
		{"investigate", "--agentgateway-sqlite", ""},
		{"investigate", "--agentgateway-db=false"},
		{"investigate", "--agentgateway-db", "--database-url-file", "postgresql://PRIVATE_SECRET"},
		{"what-if", "--agentgateway-db", "--summaries", "PRIVATE_INPUT"},
		{"what-if", "--agentgateway-db", "--period", "2026-10-07", "--from", "claude-sonnet-5-5", "--to", "gpt-6.1-sol", "--fraction", "0.5", "--scope-key", "PRIVATE_KEY"},
	} {
		calls := 0
		code, out, errs := databaseRun(args, func(context.Context, exportdata.Options) (exportdata.Result, error) {
			calls++
			return exportdata.Result{}, errors.New("PRIVATE_SECRET")
		})
		if code != 2 || calls != 0 || out != "" || strings.Contains(errs, "PRIVATE_") {
			t.Fatalf("validation/privacy: %d %d %s %s", code, calls, out, errs)
		}
	}
	for _, failure := range []error{exportdata.ErrCredentials, exportdata.ErrSchema, errors.New("postgres://PRIVATE_SECRET@PRIVATE_HOST")} {
		code, out, errs := databaseRun([]string{"investigate", "--agentgateway-db"}, func(context.Context, exportdata.Options) (exportdata.Result, error) {
			return exportdata.Result{}, failure
		})
		if code != 1 || out != "" || strings.Contains(errs, "PRIVATE_") || strings.Contains(errs, "LITELLM") || strings.Contains(errs, "LiteLLM") {
			t.Fatalf("source error leak: %d %s %s", code, out, errs)
		}
	}
	if code, _, errs := databaseRun([]string{"investigate", "--agentgateway-sqlite", "PRIVATE_DB"}, nil); code != 1 || !strings.Contains(errs, "offline caller") {
		t.Fatal("offline embedding acquired a database capability")
	}
}
