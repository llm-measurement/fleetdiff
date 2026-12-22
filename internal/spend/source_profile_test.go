// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package spend

import (
	"github.com/llm-measurement/fleetdiff/internal/reprice"
	"testing"
)

func TestGatewaySessionNamespaceDoesNotInventKey(t *testing.T) {
	key := []byte("synthetic-source-namespace-secret-32-bytes")
	row := Row{Values: map[string]string{"session_id": "session-private"}}
	if _, known, err := groupIdentity(row, "session", key); err != nil || known {
		t.Fatal("legacy unnamespaced session changed")
	}
	a, known, err := groupIdentity(row, "session", key, "agentgateway-request-logs")
	if err != nil || !known {
		t.Fatal("source-scoped session missing")
	}
	b, _, err := groupIdentity(row, "session", key, "different-source")
	if err != nil || a == b {
		t.Fatal("source namespaces not separated")
	}
	if _, known, err := groupIdentity(row, "key", key, "agentgateway-request-logs"); err != nil || known || row.Values["api_key"] != "" {
		t.Fatal("source namespace fabricated an API key")
	}
}

func TestGatewayRoutingAndRepriceDoNotInventServedModel(t *testing.T) {
	rows := []map[string]string{routingSample("one", "2026-09-01", 11, 3), routingSample("two", "2026-09-02", 11, 3)}
	for _, row := range rows {
		delete(row, "api_key")
		delete(row, "model_id")
		delete(row, "attempted_fallbacks")
		row["model_group"] = "PRIVATE_SELECTED"
	}
	rows[0]["model"] = "PRIVATE_RECORDED_RESPONSE"
	rows[1]["model"] = ""
	o := routingOptions(t)
	o.SourceNamespace = "agentgateway-request-logs"
	o.RecordedResponseModel = true
	o.GroupBy = "session"
	r := routingReport(t, rows, o)
	a, b := r.RoutingAudit.Coverage.Before, r.RoutingAudit.Coverage.After
	if a.SelectedModel.KnownRows != 1 || b.SelectedModel.KnownRows != 1 || a.RecordedResponseModel.KnownRows != 1 || b.RecordedResponseModel.MissingRows != 1 || a.DeploymentID.MissingRows != 1 {
		t.Fatal("selected/response/deployment identities conflated")
	}
	if r.RoutingAudit.ModelRows.Before.UnknownModelRows != 0 || r.RoutingAudit.ModelRows.After.UnknownModelRows != 1 {
		t.Fatal("response model absent or invented")
	}
	assertRoutingPrivate(t, r)
	row := routingRepriceRow("one")
	delete(row, "model_id")
	row["model"] = ""
	var observed reprice.Record
	source, err := ReadGatewayReprice(routingRepriceFile(t, ".jsonl", []map[string]any{row}), repriceDay, func(r reprice.Record) error { observed = r; return nil }, true)
	if err != nil {
		t.Fatal(err)
	}
	if source.Kind != "agentgateway-spend" || observed.Model != "" || observed.ServedIdentityKnown || source.Attribution.ServedIdentity.Unknown != 1 {
		t.Fatal("what-if filled a missing response model from selected/deployment")
	}
}
