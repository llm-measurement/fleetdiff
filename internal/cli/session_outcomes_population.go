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

func renderSessionOutcomePopulation(out io.Writer, window spend.SessionOutcomeWindow) {
	population := window.ExcludedOutcomes
	fmt.Fprintf(out, "  Excluded sessions with outcomes: %s accepted; %s rejected; known spend: %s.\n",
		spendNumber(population.AcceptedSessions), spendNumber(population.RejectedSessions),
		sessionOutcomeKnownUSD(population.KnownSpendUSD))
	fmt.Fprintf(out, "  Sessions without outcomes: %s; known spend: %s; %s missing spend; %s invalid spend.\n",
		spendNumber(window.Coverage.MissingOutcomes), sessionOutcomeKnownUSD(window.UnlabeledKnownSpendUSD),
		spendNumber(window.UnlabeledMissingSpend), spendNumber(window.UnlabeledInvalidSpend))
	fmt.Fprintln(out, "  Unlabeled spend is outside both cost ratios; no outcome is inferred. Known spend is not a total when costs are missing.")
}

func renderSessionOutcomeFloor(out io.Writer, floor *spend.SessionOutcomeCostFloor) {
	if floor != nil {
		population := floor.Population
		if floor.CostPerAcceptedAtLeastUSD == nil {
			fmt.Fprintln(out, "  Cost floor: unavailable; no accepted sessions among all owned sessions with outcomes.")
		} else {
			fmt.Fprintf(out, "  Cost per accepted session, including exclusions: at least %s "+
				"(known spend on every outcome-labeled session / all accepted sessions).\n",
				sessionOutcomeFloorUSD(floor.CostPerAcceptedAtLeastUSD))
		}
		fmt.Fprintf(out, "  All owned sessions with outcomes: %s accepted; %s rejected; known spend: %s.\n",
			spendNumber(population.AcceptedSessions), spendNumber(population.RejectedSessions),
			sessionOutcomeKnownUSD(population.KnownSpendUSD))
		fmt.Fprintf(out, "  This floor is not the headline cohort ratio; missing spend is not zero "+
			"(%s sessions missing spend; %s invalid). It covers observed sessions, not unseen requests.\n",
			spendNumber(population.MissingSpend), spendNumber(population.InvalidSpend))
	}
}

func sessionOutcomeKnownUSD(value *string) string {
	if value == nil {
		return "unavailable"
	}
	// Retain every source digit for known-spend totals.
	whole, fraction, _ := strings.Cut(*value, ".")
	if len(fraction) < 2 {
		fraction += strings.Repeat("0", 2-len(fraction))
	}
	return "$" + whole + "." + fraction
}

func sessionOutcomeFloorUSD(value *string) string {
	if value == nil {
		return "unavailable"
	}
	amount, ok := new(big.Rat).SetString(*value)
	if !ok || amount.Sign() < 0 {
		return "unknown"
	}
	if amount.Sign() == 0 {
		return usdFixed(amount, 2)
	}
	digits := 6
	scale := big.NewInt(1_000_000)
	scaled := new(big.Int).Mul(amount.Num(), scale)
	// Extend precision only when six places would hide a nonzero floor.
	for scaled.Cmp(amount.Denom()) < 0 {
		scaled.Mul(scaled, big.NewInt(10))
		scale.Mul(scale, big.NewInt(10))
		digits++
	}
	// Truncate first so the shared currency formatter has no remainder to round.
	units := new(big.Int).Quo(scaled, amount.Denom())
	return usdFixed(new(big.Rat).SetFrac(units, scale), digits)
}
