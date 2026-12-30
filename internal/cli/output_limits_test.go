// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/llm-measurement/fleetdiff/internal/inspect"
	"github.com/llm-measurement/fleetdiff/internal/reprice"
)

func limitCapture(spans ...string) string {
	var rows []string
	for _, attrs := range spans {
		rows = append(rows, `{"attributes":[`+attrs+`]}`)
	}
	return `{"resourceSpans":[{"scopeSpans":[{"spans":[` + strings.Join(rows, ",") + `]}]}]}`
}

func runLimits(t *testing.T, raw string, opts ...string) string {
	t.Helper()
	var out, errs bytes.Buffer
	code := RunWithInput(append(append([]string{"inspect"}, opts...), "-"), strings.NewReader(raw), &out, &errs)
	if code != 0 || errs.Len() > 0 || strings.Contains(out.String(), "PRIVATE") {
		t.Fatalf("exit %d, stderr %q, or leaked a private value", code, errs.String())
	}
	return out.String()
}

func TestReleaseBinaryOutputLimits(t *testing.T) {
	binary := os.Getenv("FLEETDIFF_RELEASE_BINARY")
	if binary == "" {
		t.Skip("set FLEETDIFF_RELEASE_BINARY to test a packaged executable")
	}
	prices, _, err := reprice.Bundled()
	if err != nil || len(prices.Models) == 0 {
		t.Fatal("missing public prices")
	}
	public := prices.Models[0].ID
	const private, route = "PRIVATE-model", "PRIVATE-route"
	span := func(model string) string {
		return limitString("gen_ai.request.model", model) + "," + limitString("app.route", route) +
			`,{"key":"gen_ai.request.max_tokens","value":{"intValue":"40"}},{"key":"gen_ai.usage.output_tokens","value":{"intValue":"12"}}`
	}
	raw := limitCapture(span(public), span(private))
	run := func(opts ...string) []inspect.RouteOutput {
		t.Helper()
		args := append([]string{"inspect", "--format", "json", "--output-limits"}, opts...)
		cmd := exec.Command(binary, append(args, "-")...)
		cmd.Stdin = strings.NewReader(raw)
		data, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatal(err, string(data))
		}
		if bytes.Contains(data, []byte(private)) || bytes.Contains(data, []byte(route)) != slices.Contains(opts, "--show-route-values") {
			t.Fatal("unexpected disclosure in packaged output")
		}
		var report inspect.Report
		if json.Unmarshal(data, &report) != nil || report.OutputLimits == nil {
			t.Fatal("missing output limits")
		}
		return report.OutputLimits.Routes
	}
	rows := run()
	if len(rows) != 2 || !((rows[0].Model == public && rows[1].Model == "") || (rows[1].Model == public && rows[0].Model == "")) {
		t.Fatal("expected one public model and one alias")
	}
	if rows := run("--route-attribute", "app.route"); len(rows) != 1 || rows[0].RouteValue != "" {
		t.Fatal("expected a hidden custom route")
	}
	if rows := run("--route-attribute", "app.route", "--show-route-values"); len(rows) != 1 || rows[0].RouteValue != route {
		t.Fatal("missing opted-in custom route")
	}
}

func TestInspectOutputLimits(t *testing.T) {
	const (
		model  = `{"key":"gen_ai.request.model","value":{"stringValue":"PRIVATE-model"}}`
		limit  = `,{"key":"gen_ai.request.max_tokens","value":{"intValue":"40"}}`
		same   = `,{"key":"gen_ai.request.max_completion_tokens","value":{"stringValue":"40"}}`
		other  = `,{"key":"gen_ai.request.max_output_tokens","value":{"intValue":"8192"}}`
		output = `,{"key":"gen_ai.usage.output_tokens","value":{"intValue":"40"}}`
		zero   = `,{"key":"gen_ai.usage.completion_tokens","value":{"intValue":"0"}}`
	)
	raw := limitCapture(
		model+limit+same+output+`,{"key":"gen_ai.response.finish_reasons","value":{"arrayValue":{"values":[{"stringValue":"length"}]}}}`,
		model+limit+zero,
		model+limit+`,{"key":"gen_ai.usage.output_tokens","value":{"intValue":"42"}}`,
		model+limit+output+zero,
		model+limit+output+`,{"key":"gen_ai_sketch.usage.output.provenance","value":{"stringValue":"unavailable"}}`,
		model+limit+output+`,{"key":"gen_ai_sketch.usage.output.provenance","value":{"stringValue":"inferred"}}`,
		model+other,
		model+limit+other+output,
		model+`,{"key":"gen_ai.request.max_tokens","value":{"intValue":"-1"}}`,
		model+output,
		`{"key":"gen_ai.operation.name","value":{"stringValue":"chat"}}`+other+zero,
		`{"key":"gen_ai.operation.name","value":{"stringValue":"execute_tool"}},`+model+limit+output,
	)
	if out := runLimits(t, raw, "--format", "json"); strings.Contains(out, "output_limits") {
		t.Fatal("opt-in field on plain inspection")
	}
	var r inspect.Report
	out := runLimits(t, raw, "--output-limits", "--format", "json", "--top", "1")
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}
	if r.OutputLimits == nil || len(r.OutputLimits.Routes) != 2 {
		t.Fatal("missing route grouping")
	}
	a, b := r.OutputLimits.Routes[0], r.OutputLimits.Routes[1]
	if a.Hash != "" || a.Attempts != 10 || a.InvalidLimit != 2 || a.MissingLimit != 1 || len(a.Limits) != 2 || a.Limits[1].Output != nil {
		t.Fatalf("coverage %+v", a)
	}
	v := a.Limits[0]
	if v.Attempts != 6 || v.Paired != 3 || v.Inferred != 1 || v.AtLimit != 1 || v.AboveLimit != 1 || v.LengthStops != 1 || v.UnknownOrigin != 3 || v.Requested != 40 || v.Output == nil || *v.Output != (inspect.OutputQuantiles{P50: 40, P95: 42, P99: 42, Max: 42}) {
		t.Fatalf("paired usage %+v", v)
	}
	if b.Alias != "unattributed" || b.Limits[0].Output.Max != 0 {
		t.Fatalf("missing route or zero %+v", b)
	}
	text := runLimits(t, raw, "--output-limits", "--top", "1", "--show-names")
	for _, s := range []string{"requested 40  paired 3/6", "p50 40  p95 42", "1 more limits", "1 more routes"} {
		if !strings.Contains(text, s) {
			t.Errorf("missing %q", s)
		}
	}
}

func TestOutputLimitsCustomGrouping(t *testing.T) {
	const first = `{"key":"gen_ai.request.model","value":{"stringValue":"PRIVATE-model"}},{"key":"my.route","value":{"stringValue":"PRIVATE-A"}},{"key":"gen_ai.request.max_tokens","value":{"intValue":"400"}},{"key":"gen_ai.usage.output_tokens","value":{"intValue":"27"}}`
	data := limitCapture(first, strings.Replace(first, "PRIVATE-A", "PRIVATE-B", 1))
	opts := []string{"--format", "json", "--output-limits", "--route-attribute", "my.route", "--show-hashes"}
	var r inspect.Report
	if err := json.Unmarshal([]byte(runLimits(t, data, opts...)), &r); err != nil {
		t.Fatal(err)
	}
	routes := r.OutputLimits.Routes
	if len(routes) != 2 || routes[0].Hash == "" || routes[1].Hash == routes[0].Hash {
		t.Fatal("custom route isolation")
	}
	var out, errs bytes.Buffer
	if RunWithInput([]string{"inspect", "--route-attribute", "my.route", "-"}, strings.NewReader(data), &out, &errs) != 2 {
		t.Fatal("unconsumed selector")
	}
}

func limitString(key, value string) string {
	raw, _ := json.Marshal(value)
	return `{"key":"` + key + `","value":{"stringValue":` + string(raw) + `}}`
}

func limitRows(t *testing.T, data string, opts ...string) []inspect.RouteOutput {
	t.Helper()
	out := runLimits(t, data, append([]string{"--format", "json", "--output-limits"}, opts...)...)
	var r inspect.Report
	if err := json.Unmarshal([]byte(out), &r); err != nil || r.OutputLimits == nil {
		t.Fatal("missing output report")
	}
	return r.OutputLimits.Routes
}

func TestOutputLimitsMaxTokensStop(t *testing.T) {
	const span = `{"key":"gen_ai.request.model","value":{"stringValue":"PRIVATE-model"}},{"key":"gen_ai.request.max_tokens","value":{"intValue":"40"}},`
	for _, stop := range []string{"max_tokens", "max_output_tokens"} {
		data := limitCapture(span+limitString("gen_ai.response.finish_reasons", stop), span+limitString("gen_ai.response.finish_reasons", "end_turn"))
		rows := limitRows(t, data)
		if len(rows) != 1 || len(rows[0].Limits) != 1 || rows[0].Limits[0].LengthStops != 1 || rows[0].Limits[0].Paired != 0 {
			t.Fatalf("wrong %s count without reported usage", stop)
		}
	}
}

func TestOutputLimitsRoutesByAttempts(t *testing.T) {
	first := limitString("gen_ai.request.model", "PRIVATE-first")
	next := limitString("gen_ai.request.model", "PRIVATE-next")
	last := limitString("gen_ai.request.model", "PRIVATE-last")
	data := limitCapture(first, next, last, next, last)
	rows := limitRows(t, data)
	if len(rows) != 3 || rows[0].Alias != "route-2" || rows[1].Alias != "route-3" || rows[2].Alias != "route-1" || rows[0].Attempts != 2 || rows[2].Attempts != 1 {
		t.Fatal("order by descending attempts, then first appearance")
	}
	out := runLimits(t, data, "--output-limits", "--top", "1")
	if !strings.Contains(out, "route-2  2 attempts") || strings.Contains(out, "route-1  ") {
		t.Fatal("top route was selected before sorting")
	}
}

func TestOutputLimitsPublicModels(t *testing.T) {
	prices, _, err := reprice.Bundled()
	if err != nil || len(prices.Models) == 0 {
		t.Fatal("missing public prices")
	}
	m := prices.Models[0]
	const key = "gen_ai.request.model"
	direct := limitString(key, m.ID)
	qualified := limitString(key, m.Provider+"/"+m.ID)
	good := qualified + "," + limitString("gen_ai.provider.name", m.Provider)
	legacy := qualified + "," + limitString("gen_ai.system", m.Provider)
	bad := qualified + "," + limitString("gen_ai.provider.name", "PRIVATE-provider")
	for _, span := range []string{direct, good, legacy} {
		data := limitCapture(span)
		rows := limitRows(t, data)
		if len(rows) != 1 || rows[0].Model != m.ID || rows[0].RouteValue != "" || rows[0].Alias != "route-1" {
			t.Fatal("expected only the public ID alongside the alias")
		}
		if !strings.Contains(runLimits(t, data, "--output-limits"), "model "+m.ID) {
			t.Fatal("missing public model in text")
		}
		if strings.Contains(runLimits(t, data), m.ID) {
			t.Fatal("model disclosed without output limits")
		}
	}
	for _, data := range []string{limitCapture(qualified), limitCapture(good, bad, good), limitCapture(bad, good), limitCapture(limitString(key, " "+m.ID)), limitCapture(limitString(key, "PRIVATE-"+m.ID))} {
		for _, format := range []string{"text", "json"} {
			out := runLimits(t, data, "--output-limits", "--show-route-values", "--show-hashes", "--show-names", "--format", format, "--route-attribute", key)
			if strings.Contains(out, m.ID) || !strings.Contains(out, "route-1") {
				t.Error("unrecognized or ambiguous model did not stay aliased")
			}
		}
	}
	custom := limitCapture(limitString(key, "PRIVATE-model") + "," + limitString("app.route", m.ID))
	if strings.Contains(runLimits(t, custom, "--output-limits", "--route-attribute", "app.route"), m.ID) {
		t.Fatal("catalog lookup applied to custom route")
	}
}

func TestOutputLimitsRouteValueDisclosure(t *testing.T) {
	const value = "selected-route\n\x1b[2J\u202e"
	data := limitCapture(strings.Join([]string{
		limitString("gen_ai.request.model", "PRIVATE-model"), limitString("app.route", value),
		limitString("app.other", "PRIVATE-other"), limitString("gen_ai.request.prompt", "PRIVATE-prompt"),
		limitString("session.id", "PRIVATE-session"),
	}, ","))
	for _, format := range []string{"text", "json"} {
		plain := runLimits(t, data, "--format", format)
		if got := runLimits(t, data, "--format", format, "--show-route-values"); got != plain {
			t.Error("new flag changed plain inspection")
		}
		if strings.Contains(runLimits(t, data, "--format", format, "--output-limits", "--show-route-values"), "selected-route") {
			t.Error("unselected route disclosed")
		}
		for mask := 0; mask < 8; mask++ {
			flags := []string{"--format", format, "--output-limits", "--route-attribute", "app.route"}
			for i, flag := range []string{"--show-route-values", "--show-names", "--show-hashes"} {
				if mask&(1<<i) != 0 {
					flags = append(flags, flag)
				}
			}
			show, names, hashes := mask&1 != 0, mask&2 != 0, mask&4 != 0
			out := runLimits(t, data, flags...)
			if strings.Contains(out, "selected-route") != show || strings.Contains(out, "app.route") != names {
				t.Fatalf("unexpected value or name visibility, %v", flags)
			}
			if format == "text" {
				if strings.ContainsAny(out, "\x1b\u202e") || strings.Contains(out, strconv.QuoteToASCII(value)) != show {
					t.Fatal("route not safely quoted")
				}
				continue
			}
			var r inspect.Report
			if json.Unmarshal([]byte(out), &r) != nil || r.OutputLimits == nil || len(r.OutputLimits.Routes) != 1 {
				t.Fatal("missing route")
			}
			row := r.OutputLimits.Routes[0]
			if (row.Hash != "") != hashes || row.Model != "" || (show && row.RouteValue != value) || (!show && strings.Contains(out, `"route_value"`)) {
				t.Fatal("route value or hash mismatch")
			}
			if strings.Index(out, `"output_limits"`) < strings.Index(out, `"notes"`) {
				t.Fatal("output limits should follow the existing report")
			}
		}
	}
}

func TestOutputLimitsRouteValueErrors(t *testing.T) {
	var out, errs bytes.Buffer
	args := []string{"inspect", "--output-limits", "--route-attribute", "PRIVATE-key", "--show-route-values", "-"}
	bad := limitCapture(limitString("gen_ai.request.model", "PRIVATE-model")+","+limitString("PRIVATE-key", "PRIVATE-value")) + "\n{"
	if code := RunWithInput(args, strings.NewReader(bad), &out, &errs); code != 1 || out.Len() != 0 || strings.Contains(errs.String(), "PRIVATE") {
		t.Fatal("failed inspection disclosed input")
	}
}
