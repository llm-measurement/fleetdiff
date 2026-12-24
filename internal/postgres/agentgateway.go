// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package postgres

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/llm-measurement/fleetdiff/internal/exportdata"
)

type sourceProfile struct {
	env     string
	queries func(exportdata.Options) (string, string, error)
	schema  func(context.Context, *pgconn.PgConn, bool, bool) error
}

func profileFor(source string) (sourceProfile, error) {
	switch source {
	case "", "litellm":
		return sourceProfile{credentialEnv, queries, checkSchema}, nil
	case "agentgateway":
		return sourceProfile{"FLEETDIFF_AGENTGATEWAY_DATABASE_URL", gatewayQueries, checkGatewaySchema}, nil
	default:
		return sourceProfile{}, exportdata.ErrConfiguration
	}
}

func gatewayQueries(o exportdata.Options) (string, string, error) {
	q, err := gatewayQuery(o, false)
	return q, "", err
}

// Only these three JSON scalars cross the database boundary. In particular,
// attributes_json, error text, and the payload table are never result columns.
func gatewayQuery(o exportdata.Options, sqlite bool) (string, error) {
	if o.Start.IsZero() || o.Start.Year() < 1970 || o.End.Year() > 2200 || !o.Start.Before(o.End) || o.Daily || o.RequestTags {
		return "", exportdata.ErrConfiguration
	}
	attr := func(key string, numeric bool) string {
		kind := "'string'"
		if numeric {
			kind = "'string','number'"
		}
		if !sqlite {
			return fmt.Sprintf("CASE WHEN jsonb_typeof(attributes_json->'%s') IN (%s) THEN attributes_json->>'%s' END", key, kind, key)
		}
		kind = "'text'"
		if numeric {
			kind = "'text','integer','real'"
		}
		path := `$."` + key + `"`
		return fmt.Sprintf("CASE WHEN json_valid(attributes_json) THEN CASE WHEN json_type(attributes_json,'%s') IN (%s) THEN json_extract(attributes_json,'%s') END END", path, kind, path)
	}
	table, order := "public.request_logs", `started_at, id COLLATE "C"`
	cost := "cost"
	start, end := `to_char(started_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS.US"Z"')`, `to_char(completed_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS.US"Z"')`
	where := "started_at >= " + sqlTime(o.Start) + " AND started_at < " + sqlTime(o.End)
	if sqlite {
		table, start, end = "main.request_logs", "started_at", "completed_at"
		cost = "CASE WHEN cost IS NULL THEN NULL WHEN typeof(cost) IN ('integer','real') THEN printf('%!.17g',cost) ELSE json_extract('invalid','$') END"
		// The native writer emits UTC RFC3339. Normalize its variable fractional
		// precision as text: SQLite date functions round away sub-millisecond edges.
		stamp := func(column string) string {
			fraction := "CASE WHEN substr(" + column + ",20,1)='.' THEN rtrim(substr(" + column + ",21),'+:0Z') ELSE '' END"
			return "CASE WHEN substr(" + column + ",-6)='+00:00' OR substr(" + column + ",-1)='Z' THEN substr(" + column + ",1,19)||'.'||substr((" + fraction + ")||'000000000',1,9) ELSE json_extract('invalid','$') END"
		}
		bound := func(t time.Time) string { return "'" + t.UTC().Format("2006-01-02T15:04:05.000000000") + "'" }
		where = "(" + stamp("started_at") + ") >= " + bound(o.Start) + " AND (" + stamp("started_at") + ") < " + bound(o.End)
		order = stamp("started_at") + ", id COLLATE BINARY"
	}
	// Model calls without usage have unknown cost, even without an error marker.
	// Preserve partial usage, refusals, and non-model operations such as counting.
	cost = "CASE WHEN http_status >= 200 AND http_status < 300 AND gen_ai_operation_name IN ('chat','text_completion','responses','messages') AND input_tokens IS NULL AND output_tokens IS NULL AND total_tokens IS NULL THEN NULL ELSE " + cost + " END"
	cols := []string{
		"id AS request_id",
		`CASE gen_ai_operation_name WHEN 'chat' THEN 'completion' WHEN 'text_completion' THEN 'text_completion' WHEN 'responses' THEN 'responses' WHEN 'messages' THEN 'anthropic_messages' ELSE 'agentgateway_other' END AS call_type`,
		start + ` AS "startTime"`, end + ` AS "endTime"`,
		"CASE WHEN error IS NOT NULL THEN 'failure' WHEN http_status >= 400 THEN 'failure' WHEN http_status >= 200 AND http_status < 300 THEN 'success' END AS status",
		"gen_ai_provider_name AS custom_llm_provider", "gen_ai_response_model AS model", "gen_ai_request_model AS model_group",
		"input_tokens AS prompt_tokens", "output_tokens AS completion_tokens", "total_tokens", cost + " AS spend",
		`agentgateway_user AS "user"`, "agentgateway_group AS team_id", attr("agentgateway.session", false) + " AS session_id",
	}
	if o.UsageDetails {
		cols = append(cols, "cache_read_input_tokens", "cache_creation_input_tokens AS cache_write_input_tokens", "reasoning_tokens AS reasoning_output_tokens")
	}
	if o.Routing {
		cols = append(cols, "COALESCE("+attr("agw.ai.original_model", false)+",gen_ai_request_model) AS original_model_group", attr("retry.attempt", true)+" AS gateway_retry_count")
	}
	return "SELECT " + strings.Join(cols, ",\n") + " FROM " + table + " WHERE " + where + " ORDER BY " + order, nil
}

func checkGatewaySchema(ctx context.Context, c *pgconn.PgConn, _, _ bool) error {
	columns := map[string]uint32{"id": 25, "started_at": 1184, "completed_at": 1184, "http_status": 23, "error": 25, "gen_ai_operation_name": 25, "gen_ai_provider_name": 25, "gen_ai_request_model": 25, "gen_ai_response_model": 25, "input_tokens": 20, "output_tokens": 20, "total_tokens": 20, "cost": 701, "agentgateway_user": 25, "agentgateway_group": 25, "attributes_json": 3802, "cache_read_input_tokens": 20, "cache_creation_input_tokens": 20, "reasoning_tokens": 20}
	return schemaColumns(ctx, c, "public.request_logs", columns, map[string]bool{"id": true, "started_at": true, "completed_at": true, "attributes_json": true})
}
