// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package cli

import (
	"fmt"
	"io"
	"math/big"
	"strings"

	"github.com/llm-measurement/fleetdiff/internal/spend"
)

func renderCachePauses(out io.Writer, r spend.CachePauseReport) {
	fmt.Fprintln(out, "\nCache writes after pauses")
	e := r.MatchedEstimate
	if e.SharePercent == nil {
		fmt.Fprintf(out, "Estimated cost share going to cache writes after pauses is unavailable on %s complete catalog-priced rows.\n", spendNumber(e.Rows))
	} else {
		fmt.Fprintf(out, "%s%% of estimated cost on %s complete catalog-priced rows went to cache writes after pauses.\n", *e.SharePercent, spendNumber(e.Rows))
	}
	amounts := usdCompared(e.PauseWriteUSD, e.TotalUSD)
	fmt.Fprintf(out, "Matched estimate: %s pause writes / %s total. Catalog %s.\n", amounts[0], amounts[1], r.CatalogDate)
	fmt.Fprintf(out, "Unpriced model/provider pairs: %s.\n", spendNumber(r.UnpricedModels))
	fmt.Fprintf(out, "TTL source: logged per-row split where present; fallback %s. Split rows: %s; fallback rows: %s; invalid split rows: %s.\n", r.AssumedTTL, spendNumber(r.SplitRows), spendNumber(r.FallbackRows), spendNumber(r.InvalidSplitRows))
	renderCachePauseTimingAvailability(out, r)
	if r.MostlySingletonSessions {
		fmt.Fprintln(out, "Most observed sessions contain one call; verify session propagation: docs/CACHE_PAUSES.md#verify-session-propagation.")
	}
	renderCachePauseConcentration(out, r)
	for _, row := range []struct {
		name   string
		amount spend.CachePauseAmount
	}{{"Session start", r.SessionStart}, {"Within per-row TTL", r.WithinTTL}, {"After pauses", r.AfterPauses}} {
		renderCachePauseAmount(out, row.name, row.amount)
	}
	renderCachePauseBuckets(out, "After-pause gap classes", r.GapClasses)
	renderCachePauseBuckets(out, "After-pause providers", r.Providers)
	renderCachePauseCoverage(out, r.Coverage)
	renderCachePauseRowCounts(out, "Skipped predecessor rows by scope", r.SkippedPredecessors)
	renderCachePauseRowCounts(out, "Provider write reporting unknown (missing counts)", r.WriteReportingUnavailable)
	fmt.Fprintln(out, "Selected model-call denominators")
	d := r.Denominators
	fmt.Fprintf(out, "  Rows: %s; known write tokens: %s; missing write rows: %s; invalid write rows: %s.\n", spendNumber(d.Rows), spendNumber(d.WriteTokens), spendNumber(d.MissingWriteRows), spendNumber(d.InvalidWriteRows))
	fmt.Fprintf(out, "  Stored zero-write rows: %s.\n", spendNumber(d.StoredZeroWriteRows))
	fmt.Fprintf(out, "  Known input tokens: %s; missing input rows: %s; invalid input rows: %s.\n", spendNumber(d.InputTokens), spendNumber(d.MissingInputRows), spendNumber(d.InvalidInputRows))
	if d.RecordedSpendUSD == nil {
		fmt.Fprint(out, "  Recorded spend total: unavailable")
	} else {
		fmt.Fprintf(out, "  Recorded spend total: %s", usdText(*d.RecordedSpendUSD))
	}
	fmt.Fprintf(out, "; missing spend rows: %s; invalid spend rows: %s.\n", spendNumber(d.MissingSpendRows), spendNumber(d.InvalidSpendRows))
	fmt.Fprintf(out, "  Matched catalog-estimate rows: %s of %s selected model-call rows.\n", spendNumber(e.Rows), spendNumber(d.Rows))
	renderCachePauseBuckets(out, "Top sessions by after-pause write tokens", r.TopSessions)
	fmt.Fprintln(out, "Write buckets count row/TTL parts; a split row can appear in both lifetimes. Matched-estimate and selected-row counts count each request once.")
	fmt.Fprintln(out, "Limits: catalog estimates are not recorded charges; write subtotals exclude unpriced parts. Request-start gaps within session/model/provider chains do not prove cache expiry or repeated prefixes. Missing writes are unknown, stored zeros may be adapter-normalized, and incomplete history or generated session IDs limit attribution. See docs/CACHE_PAUSES.md.")
}

func renderCachePauseTimingAvailability(out io.Writer, r spend.CachePauseReport) {
	if r.SplitRows > 0 || r.FallbackRows > 0 {
		return
	}
	if len(r.Coverage) == 0 {
		fmt.Fprintln(out, "Timing attribution unavailable: no rows in the selected period.")
		return
	}
	reasons := make([]string, 0, len(r.Coverage))
	for _, row := range r.Coverage {
		reasons = append(reasons, fmt.Sprintf("%s: %s", row.Name, spendNumber(row.Rows)))
	}
	fmt.Fprintf(out, "Timing attribution unavailable: all selected rows were excluded (%s).\n", strings.Join(reasons, "; "))
}

func renderCachePauseConcentration(out io.Writer, r spend.CachePauseReport) {
	total, ok := new(big.Rat).SetString(r.AfterPauses.EstimatedUSD)
	if !ok || total.Sign() <= 0 {
		return
	}
	short := new(big.Rat)
	for _, row := range r.GapClasses {
		if row.Name != "5m/(5m,10m]" && row.Name != "5m/(10m,30m]" {
			continue
		}
		cost, valid := new(big.Rat).SetString(row.EstimatedUSD)
		if !valid || cost.Sign() < 0 {
			return
		}
		short.Add(short, cost)
	}
	if new(big.Rat).Mul(short, big.NewRat(2, 1)).Cmp(total) > 0 {
		fmt.Fprintln(out, "More than half of the priced pause-write estimate followed gaps of 5 to 30 minutes (five-minute TTL write parts only).")
	}
}

func renderCachePauseAmount(out io.Writer, name string, a spend.CachePauseAmount) {
	fmt.Fprintf(out, "  %s: write parts: %s; write tokens: %s; estimated write subtotal %s (priced parts: %s; unpriced parts: %s, unpriced write tokens: %s).\n", name, spendNumber(a.Rows), spendNumber(a.WriteTokens), usdText(a.EstimatedUSD), spendNumber(a.PricedRows), spendNumber(a.UnpricedRows), spendNumber(a.UnpricedTokens))
}

func renderCachePauseRowCounts(out io.Writer, title string, rows []spend.CachePauseBucket) {
	fmt.Fprintln(out, title)
	if len(rows) == 0 {
		fmt.Fprintln(out, "  None recorded.")
	}
	for _, row := range rows {
		fmt.Fprintf(out, "  %s: rows: %s.\n", row.Name, spendNumber(row.Rows))
	}
}

func renderCachePauseCoverage(out io.Writer, rows []spend.CachePauseBucket) {
	fmt.Fprintln(out, "Excluded rows")
	if len(rows) == 0 {
		fmt.Fprintln(out, "  None recorded.")
	}
	for _, row := range rows {
		fmt.Fprintf(out, "  %s: %s rows; ", row.Name, spendNumber(row.Rows))
		if row.KnownWriteRows == 0 {
			fmt.Fprintln(out, "write count unavailable.")
		} else {
			fmt.Fprintf(out, "%s known write tokens from %s rows.\n", spendNumber(row.WriteTokens), spendNumber(row.KnownWriteRows))
		}
	}
}

func renderCachePauseBuckets(out io.Writer, title string, rows []spend.CachePauseBucket) {
	fmt.Fprintln(out, title)
	if len(rows) == 0 {
		fmt.Fprintln(out, "  None recorded.")
	}
	for _, row := range rows {
		renderCachePauseAmount(out, row.Name, row.CachePauseAmount)
	}
}
