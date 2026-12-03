// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package spend

import (
	"math/big"

	"github.com/llm-measurement/fleetdiff/internal/accounting"
	"github.com/llm-measurement/fleetdiff/internal/reprice"
	commonpb "go.opentelemetry.io/proto/slim/otlp/common/v1"
)

func pauseNumber(value string) (uint64, bool) {
	n, ok, err := accounting.Number(&commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: value}})
	return n, ok && err == nil
}

func pauseProvider(provider string) string {
	switch provider {
	case "anthropic", "bedrock", "vertex_ai", "openai", "azure", "gemini":
		return provider
	default:
		return "other_or_missing"
	}
}

func (r *pauseReview) observe(row Row, x *pauseRow) error {
	v := row.Values
	x.write, x.writeOK = pauseNumber(v["cache_write_input_tokens"])
	x.input, _ = pauseNumber(v["prompt_tokens"])
	x.read, _ = pauseNumber(v["cache_read_input_tokens"])
	x.output, _ = pauseNumber(v["completion_tokens"])
	if operation(v["call_type"]) == "" || v["rejection_kind"] != "" {
		x.exclusion = "non_model_call"
		return nil
	}
	if err := r.denominators(v, x); err != nil {
		return err
	}
	if v["cache_write_input_tokens"] == "" {
		if err := r.add("reporting/"+x.provider, *x); err != nil {
			return err
		}
	}
	x.exclusion = pauseExclusion(v, x)
	if x.exclusion == "" && x.predecessor != pauseProcessed {
		x.exclusion = x.predecessor.label()
	}
	if x.exclusion == "" {
		x.exclusion = r.splitUsage(v, x)
	}
	x.usageOK = pauseUsageComplete(v, x)
	if input, ok := pauseNumber(v["prompt_tokens"]); ok && x.exclusion == "" {
		x.catalog = r.prices[reprice.PublicModelID(v["model"], v["custom_llm_provider"])]
		x.price = r.quote(x.catalog, input, r.report.AssumedTTL)
		x.priced = x.price != nil
	}
	return nil
}

func pauseExclusion(v map[string]string, x *pauseRow) string {
	if v["session_id"] == "" {
		return "missing_session"
	}
	if v["model"] == "" {
		return "missing_model"
	}
	if v["cache_write_input_tokens"] == "" {
		return "missing_write_tokens"
	}
	if !x.writeOK {
		return "invalid_write_tokens"
	}
	if input, ok := pauseNumber(v["prompt_tokens"]); ok && x.write > input {
		return "invalid_write_subset"
	}
	return ""
}

func pauseUsageComplete(v map[string]string, x *pauseRow) bool {
	for _, name := range []string{"prompt_tokens", "completion_tokens", "cache_read_input_tokens", "cache_write_input_tokens"} {
		if _, ok := pauseNumber(v[name]); !ok {
			return false
		}
	}
	subsets, err := accounting.AddBounded(x.read, x.write)
	return err == nil && subsets <= x.input
}

func (r *pauseReview) splitUsage(v map[string]string, x *pauseRow) string {
	a, b := v["cache_write_5m_input_tokens"], v["cache_write_1h_input_tokens"]
	if a == "" && b == "" {
		r.report.FallbackRows++
		return ""
	}
	var ok5, ok1 bool
	x.write5m, ok5 = pauseNumber(a)
	x.write1h, ok1 = pauseNumber(b)
	sum, err := accounting.AddBounded(x.write5m, x.write1h)
	if !ok5 || !ok1 || err != nil || sum != x.write {
		r.report.InvalidSplitRows++
		return "invalid_or_incomplete_ttl_split"
	}
	x.split = true
	r.report.SplitRows++
	return ""
}

func (r *pauseReview) denominators(v map[string]string, x *pauseRow) error {
	d := &r.report.Denominators
	d.Rows++
	if x.writeOK && x.write == 0 {
		d.StoredZeroWriteRows++
	}
	for _, c := range []struct {
		name                    string
		value                   uint64
		total, missing, invalid *uint64
	}{
		{"cache_write_input_tokens", x.write, &d.WriteTokens, &d.MissingWriteRows, &d.InvalidWriteRows},
		{"prompt_tokens", x.input, &d.InputTokens, &d.MissingInputRows, &d.InvalidInputRows},
	} {
		if v[c.name] == "" {
			(*c.missing)++
			continue
		}
		if _, ok := pauseNumber(v[c.name]); !ok {
			(*c.invalid)++
			continue
		}
		var err error
		*c.total, err = accounting.AddBounded(*c.total, c.value)
		if err != nil {
			return err
		}
	}
	if v["spend"] == "" {
		d.MissingSpendRows++
	} else if cost, ok := costValue(v["spend"]); ok {
		r.spend.Add(&r.spend, cost)
	} else {
		d.InvalidSpendRows++
	}
	return nil
}

func pauseTokenCost(tokens uint64, rate string) *big.Rat {
	r, ok := costValue(rate)
	if !ok {
		return nil
	}
	r.Mul(r, new(big.Rat).SetInt(new(big.Int).SetUint64(tokens)))
	return r.Quo(r, big.NewRat(1_000_000, 1))
}

func (r *pauseReview) add(name string, x pauseRow) error {
	a := r.groups[name]
	if a == nil {
		a = &pauseAmount{}
		r.groups[name] = a
	}
	a.Rows++
	if x.writeOK {
		a.KnownWriteRows++
	}
	var err error
	a.WriteTokens, err = accounting.AddBounded(a.WriteTokens, x.write)
	if err != nil {
		return err
	}
	if x.priced && x.writeOK {
		a.PricedRows++
		a.cost.Add(&a.cost, pauseTokenCost(x.write, x.price.CacheWrite))
	} else {
		a.UnpricedRows++
		a.UnpricedTokens, err = accounting.AddBounded(a.UnpricedTokens, x.write)
	}
	return err
}

func (r *pauseReview) estimate(x, rates pauseRow, writes, pauses *big.Rat) {
	r.report.MatchedEstimate.Rows++
	for _, c := range []struct {
		tokens uint64
		rate   string
	}{
		{x.input - x.read - x.write, rates.price.Input}, {x.read, rates.price.CacheRead},
		{x.output, rates.price.Output},
	} {
		r.total.Add(&r.total, pauseTokenCost(c.tokens, c.rate))
	}
	r.total.Add(&r.total, writes)
	r.pauseCost.Add(&r.pauseCost, pauses)
}
