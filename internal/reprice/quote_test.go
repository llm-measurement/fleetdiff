// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package reprice

import "testing"

func TestForPromptUsesExactBoundaryAndExplicitTTL(t *testing.T) {
	prices, _, err := Bundled()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range prices.Models {
		if p.ID != "claude-haiku-5-5" {
			continue
		}
		for _, c := range []struct {
			n         uint64
			ttl, rate string
			ok        bool
		}{
			{100000, "5m", "0.125", true}, {100001, "5m", "0.625", true},
			{100000, "1h", "0.20", true}, {100001, "1h", "1", true}, {100000, "30m", "", false},
		} {
			got, ok := p.ForPrompt(c.n, c.ttl)
			if ok != c.ok || ok && got.CacheWrite != c.rate {
				t.Fatalf("%+v: %+v %v", c, got, ok)
			}
		}
	}
	p := Price{InputTierMax: 100, CacheWriteTTL: "5m", CacheWrite: "1"}
	if _, ok := p.ForPrompt(101, "5m"); ok {
		t.Fatal("tier cap ignored")
	}
	if _, ok := p.ForPrompt(100, "1h"); ok {
		t.Fatal("unknown TTL guessed")
	}
	if _, ok := p.ForPrompt(100, "5m"); !ok {
		t.Fatal("flat rate rejected")
	}
}
