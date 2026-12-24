// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package spend

import "math/big"

type sessionOutcomePopulationBuilder struct {
	population SessionOutcomePopulation
	known      big.Rat
}

func (builder *sessionOutcomePopulationBuilder) add(state *sessionOutcomeState, label sessionOutcome) {
	if label == outcomeUnknown {
		return
	}
	if label == outcomeAccepted {
		builder.population.AcceptedSessions++
	} else {
		builder.population.RejectedSessions++
	}
	if state.missingSpend {
		builder.population.MissingSpend++
	}
	if state.invalidSpend {
		builder.population.InvalidSpend++
	}
	builder.known.Add(&builder.known, &state.spend)
}

func (builder *sessionOutcomePopulationBuilder) finish() SessionOutcomePopulation {
	population := builder.population
	if population.AcceptedSessions+population.RejectedSessions != 0 {
		text := costText(&builder.known)
		population.KnownSpendUSD = &text
	}
	return population
}

func (builder *sessionOutcomePopulationBuilder) floor() *SessionOutcomeCostFloor {
	if builder.population.MissingSpend+builder.population.InvalidSpend == 0 {
		return nil
	}
	floor := &SessionOutcomeCostFloor{Population: builder.finish()}
	if builder.population.AcceptedSessions != 0 {
		text := sessionOutcomeFloorText(&builder.known, builder.population.AcceptedSessions)
		floor.CostPerAcceptedAtLeastUSD = &text
	}
	return floor
}

func sessionOutcomeFloorText(spend *big.Rat, accepted uint64) string {
	ratio := new(big.Rat).Quo(spend, new(big.Rat).SetInt(new(big.Int).SetUint64(accepted)))
	if _, exact := ratio.FloatPrec(); exact {
		return costText(ratio)
	}
	// A lower bound must never round upward, including at sub-cent precision.
	digits, _ := spend.FloatPrec()
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(digits+12)), nil)
	quotient := new(big.Int).Quo(new(big.Int).Mul(ratio.Num(), scale), ratio.Denom())
	return costText(new(big.Rat).SetFrac(quotient, scale))
}
