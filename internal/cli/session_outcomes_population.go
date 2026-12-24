// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/llm-measurement/fleetdiff/internal/spend"
)

func renderSessionOutcomePopulation(out io.Writer, window spend.SessionOutcomeWindow) {
	population := window.ExcludedOutcomes
	fmt.Fprintf(out, "  Excluded sessions with outcomes: %s accepted; %s rejected; known spend: %s.\n",
		spendNumber(population.AcceptedSessions), spendNumber(population.RejectedSessions),
		sessionOutcomeKnownUSD(population.KnownSpendUSD))
	if floor := window.AllOutcomesFloor; floor != nil {
		population = floor.Population
		fmt.Fprintf(out, "  All owned sessions with outcomes: %s accepted; %s rejected; known spend: %s.\n",
			spendNumber(population.AcceptedSessions), spendNumber(population.RejectedSessions),
			sessionOutcomeKnownUSD(population.KnownSpendUSD))
		if floor.CostPerAcceptedAtLeastUSD == nil {
			fmt.Fprintln(out, "  Cost floor: unavailable; no accepted sessions among all owned sessions with outcomes.")
		} else {
			fmt.Fprintf(out, "  Cost per accepted session, including exclusions: at least %s "+
				"(known spend on every outcome-labeled session / all accepted sessions).\n",
				sessionOutcomeKnownUSD(floor.CostPerAcceptedAtLeastUSD))
		}
		fmt.Fprintf(out, "  This floor is not the headline cohort ratio; missing spend is not zero "+
			"(%s sessions missing spend; %s invalid). It covers observed sessions, not unseen requests.\n",
			spendNumber(population.MissingSpend), spendNumber(population.InvalidSpend))
	}
}

func sessionOutcomeKnownUSD(value *string) string {
	if value == nil {
		return "unavailable"
	}
	// Retain every source/floor digit; rounding an 'at least' value could overstate it.
	whole, fraction, _ := strings.Cut(*value, ".")
	if len(fraction) < 2 {
		fraction += strings.Repeat("0", 2-len(fraction))
	}
	return "$" + whole + "." + fraction
}
