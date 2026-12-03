// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package spend

import (
	"math/big"
	"time"
)

func (r *pauseReview) parts(x pauseRow, fallback string) []pauseRow {
	if !x.split {
		x.ttl = fallback
		return []pauseRow{x}
	}
	var parts []pauseRow
	for _, c := range []struct {
		ttl    string
		tokens uint64
	}{{"5m", x.write5m}, {"1h", x.write1h}} {
		if c.tokens == 0 {
			continue
		}
		part := x
		part.ttl, part.write = c.ttl, c.tokens
		part.price = r.quote(x.catalog, x.input, c.ttl)
		part.priced = part.price != nil
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		x.ttl = fallback
		return []pauseRow{x}
	}
	return parts
}

func pauseKind(start, previous time.Time, ttl time.Duration) string {
	if previous.IsZero() {
		return "start"
	}
	if start.Sub(previous) > ttl {
		return "pause"
	}
	return "within"
}

func (r *pauseReview) classifyParts(x pauseRow, previous time.Time, states map[[32]byte]*sessionState) error {
	var writeCost, pauseCost big.Rat
	parts := r.parts(x, r.report.AssumedTTL)
	complete := x.usageOK
	for _, part := range parts {
		// The review entry point validates fallback TTLs; split TTLs are fixed.
		duration, _ := time.ParseDuration(part.ttl)
		kind := pauseKind(part.start, previous, duration)
		if err := r.add(kind, part); err != nil {
			return err
		}
		if kind == "pause" {
			if err := r.addPauseGroups(part, part.start.Sub(previous), duration, states); err != nil {
				return err
			}
		}
		complete = complete && part.priced
		if !part.priced {
			r.unpricedModels[part.model] = struct{}{}
		}
		if part.priced {
			cost := pauseTokenCost(part.write, part.price.CacheWrite)
			writeCost.Add(&writeCost, cost)
			if kind == "pause" {
				pauseCost.Add(&pauseCost, cost)
			}
		}
	}
	if complete {
		r.estimate(x, parts[0], &writeCost, &pauseCost)
	}
	return nil
}
