// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/llm-measurement/fleetdiff/internal/exportdata"
)

const gatewayLimits = "One stored row is one gateway request, not one provider send. Hidden retry/failover costs are not reconstructed. Null usage/cost stays unknown; missing prices are not zero cost. Session IDs do not establish task or agent identity."
const gatewayCostBasis = "gateway-recorded floating-point cost in USD; not an invoice"
const gatewayHelp = `Read agentgateway v1.8.1 request_logs through the existing spend pipeline.

  fleetdiff investigate --agentgateway-db [--database-url-file FILE] [options]
  fleetdiff investigate --agentgateway-sqlite FILE [options]
  fleetdiff investigate --agentgateway-spend FILE [options]
  fleetdiff what-if --agentgateway-sqlite FILE --period PERIOD --from MODEL --to MODEL --fraction 0.5
  fleetdiff export agentgateway --out NEWDIR [--agentgateway-sqlite FILE] [--from UTC --to UTC]

Postgres credentials: FLEETDIFF_AGENTGATEWAY_DATABASE_URL or an owned mode-0600 file.
Remote Postgres requires verify-full. SQLite requires sqlite3 with JSON, -safe
and -deserialize, and a completed standalone snapshot of at most 256 MiB.
Live WAL databases are refused; prepare a consistent backup first.
Investigations support user, team, session groups, two periods, session review,
what-if and route audits. See docs/AGENTGATEWAY.md for bounds and column gaps.
`

func gatewayCommand(args []string) bool {
	if len(args) > 1 && args[0] == "export" && args[1] == "agentgateway" {
		return true
	}
	for _, a := range args {
		name, _, _ := strings.Cut(a, "=")
		if name == "--agentgateway-db" || name == "--agentgateway-sqlite" || name == "--agentgateway-spend" {
			return true
		}
	}
	return false
}

func gatewayArguments(args []string) ([]string, string, error) {
	bad := errors.New("choose one agentgateway database or canonical spend file; do not combine sources or unsupported daily/tag/agent options")
	result, err := gatewayArgumentPrefix(args)
	if err != nil {
		return nil, "", bad
	}
	export := args[0] == "export"
	db, local, sqlite, group, session := export, false, "", false, false
	for i := len(result); i < len(args); i++ {
		name, value, equals := strings.Cut(args[i], "=")
		switch name {
		case "--agentgateway-db":
			if equals && value != "true" {
				return nil, "", bad
			}
			db = true
		case "--agentgateway-sqlite", "--agentgateway-spend":
			value, err = gatewayArgumentValue(args, &i, value, equals)
			if err != nil {
				return nil, "", bad
			}
			if name == "--agentgateway-sqlite" {
				if sqlite != "" {
					return nil, "", bad
				}
				sqlite, db = value, true
			} else {
				if local {
					return nil, "", bad
				}
				local = true
				result = append(result, "--litellm-spend", value)
			}
		case "--litellm-db", "--litellm-spend", "--langfuse-export", "--litellm-daily-spend", "--daily", "--request-tags", "--agent-source", "--agent-tag-prefix", "--rank-by",
			"--provider-daily-counts", "--provider-model-map", "--provider-counts-contract", "--scope-key", "--scope-agent":
			return nil, "", bad
		case "--group-by":
			group = true
			value, err = gatewayArgumentValue(args, &i, value, equals)
			if err != nil || !slices.Contains([]string{"user", "team", "session"}, value) {
				return nil, "", errors.New("agentgateway groups are user, team or session")
			}
			result = append(result, "--group-by", value)
		default:
			if slices.Contains([]string{"--period", "--session-budget-usd", "--cache-pauses"}, name) {
				session = true
			}
			result = append(result, args[i])
		}
	}
	if db == local {
		return nil, "", bad
	}
	if db && !export {
		result = append(result, "--litellm-db")
	}
	if args[0] == "investigate" && !group && !session {
		result = append(result, "--group-by", "user")
	}
	return result, sqlite, nil
}

func gatewayArgumentPrefix(args []string) ([]string, error) {
	bad := errors.New("invalid agentgateway command")
	if len(args) == 0 || !slices.Contains([]string{"investigate", "what-if", "export"}, args[0]) {
		return nil, bad
	}
	if args[0] != "export" {
		return []string{args[0]}, nil
	}
	if len(args) < 2 || args[1] != "agentgateway" {
		return nil, bad
	}
	return []string{"export", "litellm"}, nil
}

func gatewayArgumentValue(args []string, index *int, value string, equals bool) (string, error) {
	if !equals {
		*index += 1
		if *index >= len(args) {
			return "", errors.New("missing gateway option value")
		}
		value = args[*index]
	}
	if strings.TrimSpace(value) == "" || strings.HasPrefix(value, "-") {
		return "", errors.New("invalid gateway option value")
	}
	return value, nil
}

func gatewayText(s string) string {
	return strings.NewReplacer(
		"FLEETDIFF_LITELLM_DATABASE_URL", "FLEETDIFF_AGENTGATEWAY_DATABASE_URL",
		"LiteLLM v1.104.0 export profile", "agentgateway v1.8.1 request_logs profile",
		"LiteLLM v1.104.0 counter unit", "gateway session grouping, not an enforced counter",
		"local LiteLLM logs", "local agentgateway logs",
		"Aliases use local keyed hashes; session identities are scoped to their API key. A recorded session need not be an agent conversation.", "Aliases use local keyed hashes; session identities are scoped to the supplied source export. A recorded session need not be an agent conversation.",
		"gateway-selected model with a recorded deployment ID; provider snapshot not confirmed.", "gateway-recorded response model; deployment unavailable; provider snapshot not confirmed.",
		"gateway-selected model + deployment, not provider-confirmed.", "gateway-recorded response model, not provider-confirmed; missing response models remain unknown.",
	).Replace(s)
}

// Adapt only source metadata on an already privacy-filtered report. The spend
// readers, hashing, accounting, and default LiteLLM report bytes are unchanged.
func gatewayMetadata(v any) {
	switch x := v.(type) {
	case map[string]any:
		for k, value := range x {
			if s, ok := value.(string); ok {
				switch k {
				case "schema", "source_contract":
					x[k] = strings.NewReplacer("fleetdiff-litellm-", "fleetdiff-agentgateway-", "litellm-1.104.0-spend-routing/v1", "agentgateway-1.8.1-request-logs-routing/v1", "litellm-spend-rows/v1", "agentgateway-request-logs/v1").Replace(s)
				case "kind":
					if s == "litellm-spend" {
						x[k] = "agentgateway-spend"
					}
				case "identity_basis":
					x[k] = "gateway-recorded response model; deployment identity unavailable; not independent provider confirmation"
				}
			} else {
				gatewayMetadata(value)
			}
		}
	case []any:
		for i, value := range x {
			if s, ok := value.(string); ok {
				x[i] = gatewayText(s)
			} else {
				gatewayMetadata(value)
			}
		}
	}
}

func runGateway(ctx context.Context, args []string, in io.Reader, out, errout io.Writer, exporter exportdata.Exporter) int {
	for _, a := range args {
		if a == "--help" || a == "-h" {
			if _, err := io.WriteString(out, gatewayHelp); err != nil {
				return 1
			}
			return 0
		}
	}
	normalized, sqlite, err := gatewayArguments(args)
	if err != nil {
		fmt.Fprintln(errout, err)
		return 2
	}
	var source exportdata.Exporter
	if exporter != nil {
		source = func(ctx context.Context, o exportdata.Options) (exportdata.Result, error) {
			o.Source, o.SQLitePath = "agentgateway", sqlite
			r, err := exporter(ctx, o)
			return r, err
		}
	}
	var b, errs bytes.Buffer
	code := runWithExporter(ctx, normalized, in, &b, &errs, source, "agentgateway-request-logs")
	if errs.Len() > 0 {
		fmt.Fprint(errout, gatewayText(errs.String()))
	}
	if code != 0 {
		return code
	}
	if len(args) > 0 && args[0] == "export" {
		_, err = io.WriteString(out, b.String())
		if err != nil {
			return 1
		}
		return 0
	}
	if bytes.HasPrefix(bytes.TrimSpace(b.Bytes()), []byte("{")) {
		var report map[string]any
		dec := json.NewDecoder(&b)
		dec.UseNumber()
		if err = dec.Decode(&report); err != nil {
			fmt.Fprintln(errout, "cannot encode agentgateway report")
			return 1
		}
		gatewayMetadata(report)
		report["source_metadata"] = map[string]string{"source": "agentgateway-request-logs", "cost_basis": gatewayCostBasis, "limits": gatewayLimits}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		err = enc.Encode(report)
	} else {
		_, err = fmt.Fprintf(out, "Source: agentgateway request_logs. Cost basis: %s.\n%s\n\n%s", gatewayCostBasis, gatewayLimits, gatewayText(b.String()))
	}
	if err != nil {
		fmt.Fprintln(errout, "cannot write agentgateway report")
		return 1
	}
	return 0
}
