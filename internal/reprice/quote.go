// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package reprice

import "math/big"

// ForPrompt selects the catalog's whole-request tier and an explicit write TTL.
// An absent TTL rate is unknown, never the catalog's default write price.
func (p Price) ForPrompt(prompt uint64, ttl string) (Price, bool) {
	index, ok := p.tierIndex(new(big.Rat).SetInt(new(big.Int).SetUint64(prompt)))
	if !ok {
		return Price{}, false
	}
	if len(p.Tiers) != 0 {
		p.CacheWriteTTL = ttl
		p = p.selectedTier(index)
	} else if p.CacheWriteTTL != ttl {
		return Price{}, false
	}
	return p, p.CacheWrite != ""
}
