// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package spend

import "github.com/llm-measurement/fleetdiff/internal/reprice"

type pausePriceKey struct {
	model, ttl, input, output, read, write string
}

// Quotes are immutable and bounded by the embedded catalog's tier/TTL pairs.
// Retained request rows hold references rather than duplicate price structs.
func (r *pauseReview) quote(model *reprice.Price, input uint64, ttl string) *reprice.Price {
	if model == nil {
		return nil
	}
	selected, ok := model.ForPrompt(input, ttl)
	if !ok {
		return nil
	}
	key := pausePriceKey{selected.ID, ttl, selected.Input, selected.Output, selected.CacheRead, selected.CacheWrite}
	if cached := r.quotes[key]; cached != nil {
		return cached
	}
	r.quotes[key] = &selected
	return &selected
}
