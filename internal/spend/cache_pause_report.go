// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package spend

import (
	"math/big"
	"slices"
	"strings"
)

func (r *pauseReview) amount(name string) CachePauseAmount {
	if a := r.groups[name]; a != nil {
		v := a.CachePauseAmount
		v.EstimatedUSD = costText(&a.cost)
		return v
	}
	return CachePauseAmount{EstimatedUSD: "0"}
}

func (r *pauseReview) finish(top int) *CachePauseReport {
	o := &r.report
	o.Providers = []CachePauseBucket{}
	o.Coverage = []CachePauseBucket{}
	o.WriteReportingUnavailable = []CachePauseBucket{}
	o.SkippedPredecessors = []CachePauseBucket{}
	o.TopSessions = []CachePauseBucket{}
	o.UnpricedModels = uint64(len(r.unpricedModels))
	o.AfterPauses, o.SessionStart, o.WithinTTL = r.amount("pause"), r.amount("start"), r.amount("within")
	for _, class := range []struct {
		ttl    string
		labels []string
	}{
		{"5m", []string{"(5m,10m]", "(10m,30m]", "(30m,60m]", ">60m"}},
		{"1h", []string{"(1h,2h]", "(2h,6h]", "(6h,12h]", ">12h"}},
	} {
		for i, label := range class.labels {
			o.GapClasses = append(o.GapClasses, CachePauseBucket{Name: class.ttl + "/" + label, CachePauseAmount: r.amount(pauseGapKey(class.ttl, i))})
		}
	}
	for name := range r.groups {
		prefix, label, _ := strings.Cut(name, "/")
		b := CachePauseBucket{Name: label, CachePauseAmount: r.amount(name)}
		switch prefix {
		case "provider":
			o.Providers = append(o.Providers, b)
		case "excluded":
			o.Coverage = append(o.Coverage, b)
		case "reporting":
			o.WriteReportingUnavailable = append(o.WriteReportingUnavailable, b)
		case "session":
			o.TopSessions = append(o.TopSessions, b)
		case "predecessor":
			o.SkippedPredecessors = append(o.SkippedPredecessors, b)
		}
	}
	for _, list := range [][]CachePauseBucket{o.Providers, o.Coverage, o.WriteReportingUnavailable, o.SkippedPredecessors} {
		slices.SortFunc(list, func(a, b CachePauseBucket) int { return strings.Compare(a.Name, b.Name) })
	}
	slices.SortFunc(o.TopSessions, func(a, b CachePauseBucket) int {
		if a.WriteTokens > b.WriteTokens {
			return -1
		}
		if a.WriteTokens < b.WriteTokens {
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	if len(o.TopSessions) > top {
		o.TopSessions = o.TopSessions[:top]
	}
	d := &o.Denominators
	if d.MissingSpendRows+d.InvalidSpendRows == 0 {
		value := costText(&r.spend)
		d.RecordedSpendUSD = &value
	}
	o.MatchedEstimate.TotalUSD, o.MatchedEstimate.PauseWriteUSD = costText(&r.total), costText(&r.pauseCost)
	if r.total.Sign() > 0 {
		share := new(big.Rat).Quo(&r.pauseCost, &r.total)
		text := share.Mul(share, big.NewRat(100, 1)).FloatString(1)
		o.MatchedEstimate.SharePercent = &text
	}
	return o
}
