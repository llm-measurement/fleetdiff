// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package cli

import (
	"fmt"
	"io"
	"strconv"

	"github.com/llm-measurement/fleetdiff/internal/inspect"
)

func renderOutputLimits(w io.Writer, r *inspect.OutputLimitReport, top int) {
	fmt.Fprintf(w, "\nRequested limits and observed output tokens by route (%s)\n", r.Grouping)
	for _, route := range r.Routes[:min(top, len(r.Routes))] {
		name := route.Alias
		if route.Model != "" {
			name += "  model " + route.Model
		}
		if route.RouteValue != "" {
			name += "  route " + strconv.QuoteToASCII(route.RouteValue)
		}
		if route.Hash != "" {
			name += " (" + route.Hash + ")"
		}
		fmt.Fprintf(w, "  %s  %d attempts, limit missing %d, invalid %d\n", name, route.Attempts, route.MissingLimit, route.InvalidLimit)
		for _, g := range route.Limits[:min(top, len(route.Limits))] {
			fmt.Fprintf(w, "    requested %d  paired %d/%d  ", g.Requested, g.Paired, g.Attempts)
			if q := g.Output; q != nil {
				fmt.Fprintf(w, "p50 %d  p95 %d  p99 %d  max %d", q.P50, q.P95, q.P99, q.Max)
			} else {
				fmt.Fprint(w, "no usable output")
			}
			fmt.Fprintf(w, "  at limit %d  above %d  length stops %d  unknown origin %d  inferred excluded %d\n", g.AtLimit, g.AboveLimit, g.LengthStops, g.UnknownOrigin, g.Inferred)
		}
		if len(route.Limits) > top {
			fmt.Fprintf(w, "    %d more limits in JSON\n", len(route.Limits)-top)
		}
	}
	if len(r.Routes) > top {
		fmt.Fprintf(w, "  %d more routes in JSON\n", len(r.Routes)-top)
	}
}
