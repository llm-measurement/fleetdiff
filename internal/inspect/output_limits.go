// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package inspect

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/llm-measurement/fleetdiff/internal/accounting"
	"github.com/llm-measurement/fleetdiff/internal/reprice"
	commonpb "go.opentelemetry.io/proto/slim/otlp/common/v1"
)

const requestModel = "gen_ai.request.model"

// Every observation is local to one model span. An omitted request limit
// cannot be reconstructed from the largest reply in a capture.
type OutputLimitReport struct {
	Grouping string        `json:"grouping"`
	Routes   []RouteOutput `json:"routes"`
}

type RouteOutput struct {
	Alias        string       `json:"alias"`
	Model        string       `json:"model,omitempty"`
	RouteValue   string       `json:"route_value,omitempty"`
	Hash         string       `json:"hash,omitempty"`
	Attempts     int          `json:"attempts"`
	MissingLimit int          `json:"missing_limit"`
	InvalidLimit int          `json:"invalid_limit"`
	Limits       []LimitUsage `json:"limits"`
}

type LimitUsage struct {
	Requested     uint64           `json:"requested"`
	Attempts      int              `json:"attempts"`
	Paired        int              `json:"paired"`
	Inferred      int              `json:"inferred"`
	UnknownOrigin int              `json:"unknown_origin"`
	AtLimit       int              `json:"at_limit"`
	AboveLimit    int              `json:"above_limit"`
	LengthStops   int              `json:"length_stops"`
	Output        *OutputQuantiles `json:"output_tokens,omitempty"`
}

type OutputQuantiles struct {
	P50 uint64 `json:"p50"`
	P95 uint64 `json:"p95"`
	P99 uint64 `json:"p99"`
	Max uint64 `json:"max"`
}

type outputGroups struct {
	showValues bool
	key        string
	routes     map[string]*routeGroup
	ordered    []*routeGroup
}

type routeGroup struct {
	RouteOutput
	groups map[uint64]*limitGroup
}

type limitGroup struct {
	LimitUsage
	values []uint64
}

func requestLimit(attrs map[string]*commonpb.AnyValue) (limit uint64, invalid bool) {
	for _, key := range []string{"gen_ai.request.max_tokens", "gen_ai.request.max_output_tokens", "gen_ai.request.max_completion_tokens"} {
		v, ok := attrs[key]
		if !ok {
			continue
		}
		n, valid, err := tokenNumber(v)
		if err != nil || !valid || n == 0 || (limit != 0 && n != limit) {
			return 0, true
		}
		limit = n
	}
	return limit, false
}

func lengthStop(v *commonpb.AnyValue) bool {
	switch v.GetStringValue() {
	case "length", "max_tokens", "max_output_tokens":
		return true
	}
	return false
}

func (a *analyzer) outputRoute(attrs map[string]*commonpb.AnyValue) *routeGroup {
	g := a.limits
	value := stringAttribute(attrs, g.key)
	key := ""
	if value != "" {
		key = fmt.Sprintf("%x", a.digest("inspect-output-route", []byte(value))[:16])
	}
	r := g.routes[key]
	if r == nil {
		r = &routeGroup{groups: make(map[uint64]*limitGroup)}
		r.Alias = fmt.Sprintf("route-%d", len(g.ordered)+1)
		if key == "" {
			r.Alias = "unattributed"
		}
		r.Hash = key
		g.routes[key] = r
		g.ordered = append(g.ordered, r)
	}
	// A qualified name is public only if every observation of this
	// route agrees. Never use a displayed label to merge two routes.
	switch {
	case g.key == requestModel:
		provider := stringAttribute(attrs, "gen_ai.provider.name")
		if attrs["gen_ai.provider.name"] == nil {
			provider = stringAttribute(attrs, "gen_ai.system")
		}
		model := reprice.PublicModelID(value, provider)
		if r.Attempts == 0 {
			r.Model = model
		} else if r.Model != model {
			r.Model = ""
		}
	case g.showValues:
		r.RouteValue = value
	}
	r.Attempts++
	return r
}

func (a *analyzer) observeOutput(attrs map[string]*commonpb.AnyValue, counts accounting.Observation) {
	r := a.outputRoute(attrs)
	n, bad := requestLimit(attrs)
	if bad {
		r.InvalidLimit++
		return
	}
	if n == 0 {
		r.MissingLimit++
		return
	}
	b := r.groups[n]
	if b == nil {
		b = &limitGroup{}
		b.Requested = n
		r.groups[n] = b
	}
	b.Attempts++
	finish := attrs["gen_ai.response.finish_reasons"]
	if lengthStop(finish) || slices.ContainsFunc(finish.GetArrayValue().GetValues(), lengthStop) {
		b.LengthStops++
	}
	q := counts.Quality
	if q["output/reported"] == 0 || q["output/conflict"] != 0 || q["output/invalid"] != 0 || q["reasoning_output/subset_violation"] != 0 {
		return
	}
	if counts.Provenance["output/inferred"] != 0 {
		b.Inferred++
		return
	}
	b.UnknownOrigin += int(counts.Provenance["output/unknown"])
	value := counts.Metrics[metricPrefix+"output_tokens_total"]
	b.values = append(b.values, value)
	if value == n {
		b.AtLimit++
	}
	if value > n {
		b.AboveLimit++
	}
}

// At most MaxSpans samples in total. Keep exact nearest ranks even for
// small groups and omit quantiles altogether when no pair is usable.
func (g *outputGroups) report(hashes bool) *OutputLimitReport {
	out := &OutputLimitReport{Grouping: "custom", Routes: []RouteOutput{}}
	if g.key == requestModel {
		out.Grouping = g.key
	}
	for _, r := range g.ordered {
		row := r.RouteOutput
		if !hashes {
			row.Hash = ""
		}
		row.Limits = []LimitUsage{}
		for _, b := range r.groups {
			v := b.LimitUsage
			v.Paired = len(b.values)
			if v.Paired > 0 {
				slices.Sort(b.values)
				rank := func(p int) uint64 { return b.values[(p*v.Paired-1)/100] }
				v.Output = &OutputQuantiles{P50: rank(50), P95: rank(95), P99: rank(99), Max: rank(100)}
			}
			row.Limits = append(row.Limits, v)
		}
		slices.SortFunc(row.Limits, func(a, b LimitUsage) int { return cmp.Compare(a.Requested, b.Requested) })
		out.Routes = append(out.Routes, row)
	}
	slices.SortStableFunc(out.Routes, func(a, b RouteOutput) int { return cmp.Compare(b.Attempts, a.Attempts) })
	return out
}
