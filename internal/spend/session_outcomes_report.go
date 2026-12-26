// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package spend

import (
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"

	"github.com/llm-measurement/fleetdiff/internal/accounting"
)

type sessionOutcomeMetricBuilder struct {
	metrics         SessionOutcomeMetrics
	spend, rejected big.Rat
}

type sessionOutcomeWindowBuilder struct {
	window            SessionOutcomeWindow
	cohort            sessionOutcomeMetricBuilder
	models            map[[32]byte]*sessionOutcomeMetricBuilder
	mixed             sessionOutcomeMetricBuilder
	excluded, labeled sessionOutcomePopulationBuilder
	unlabeledKnown    big.Rat
	intersectionMask  uint8
}

func (input *sessionOutcomeInput) report(opts SessionOutcomeOptions, mode string) (SessionOutcomeReport, error) {
	if !input.verified {
		return SessionOutcomeReport{}, errors.New("session outcome inputs must be validated before reporting")
	}
	if input.rows == 0 {
		return SessionOutcomeReport{}, errors.New("no request records in the file")
	}
	report := SessionOutcomeReport{
		Schema: "fleetdiff-session-outcomes/v1", Source: opts.Source, Grouping: "session_id_only", Hashing: mode,
		ExportCompleteness: "unknown", BoundaryWindowSeconds: opts.BoundaryWindow.Seconds(),
		Rows: input.rows, UnattributedRows: input.unattributed, Outcomes: uint64(len(input.labels.values)),
		Windows: make([]SessionOutcomeWindow, 0, len(input.periods)),
	}
	for id := range input.labels.values {
		if input.states[id] == nil {
			report.UnmatchedOutcomes++
		}
	}
	for index, period := range input.periods {
		builder := sessionOutcomeWindowBuilder{
			window:           SessionOutcomeWindow{Period: period, Models: []SessionOutcomeModel{}},
			models:           make(map[[32]byte]*sessionOutcomeMetricBuilder),
			intersectionMask: uint8(1) << index,
		}
		if err := builder.collect(input, opts); err != nil {
			return SessionOutcomeReport{}, err
		}
		report.Windows = append(report.Windows, builder.finish(input.models, opts.ShowHashes))
	}
	return report, nil
}

func (builder *sessionOutcomeWindowBuilder) collect(input *sessionOutcomeInput, opts SessionOutcomeOptions) error {
	for id, state := range input.states {
		if !builder.window.Period.contains(state.first) {
			if state.intersections&builder.intersectionMask != 0 {
				builder.window.Coverage.UnownedClipped++
			}
			continue
		}
		label := input.labels.values[id]
		if label == outcomeUnknown {
			builder.unlabeledKnown.Add(&builder.unlabeledKnown, &state.spend)
			if state.missingSpend {
				builder.window.UnlabeledMissingSpend++
			}
			if state.invalidSpend {
				builder.window.UnlabeledInvalidSpend++
			}
		}
		crosses, possible := state.clipping(builder.window.Period, input, opts)
		if input.last.Sub(state.last) <= opts.BoundaryWindow {
			builder.window.Coverage.NearExportEnd++
		}
		builder.labeled.add(state, label)
		if !builder.window.Coverage.include(state, label, crosses, possible) {
			builder.excluded.add(state, label)
			continue
		}
		if err := builder.cohort.add(state, label); err != nil {
			return err
		}
		metrics := &builder.mixed
		if state.modelKnown && !state.mixed && !state.missingModel {
			metrics = builder.models[state.model]
			if metrics == nil {
				metrics = &sessionOutcomeMetricBuilder{}
				builder.models[state.model] = metrics
			}
		}
		if err := metrics.add(state, label); err != nil {
			return err
		}
	}
	return nil
}

func (state *sessionOutcomeState) clipping(
	period Period, input *sessionOutcomeInput, opts SessionOutcomeOptions,
) (bool, bool) {
	crosses := !period.contains(state.last) || state.end.After(period.End)
	// Possible missing earlier calls can change period ownership. A tail warning
	// cannot change ownership and must not discard a long session's known cost.
	nearStart := !input.first.Before(period.Start) && state.first.Sub(period.Start) <= opts.BoundaryWindow
	return crosses, nearStart
}

func (coverage *SessionOutcomeCoverage) include(
	state *sessionOutcomeState, label sessionOutcome, crosses, possible bool,
) bool {
	coverage.Sessions++
	coverage.ZeroSpendRows += state.zeroSpendRows
	if state.missingModel {
		coverage.MissingModelSessions++
	}
	excluded := false
	if label == outcomeUnknown {
		coverage.MissingOutcomes++
		excluded = true
	}
	if state.missingSpend {
		coverage.MissingSpend++
		excluded = true
	}
	if state.invalidSpend {
		coverage.InvalidSpend++
		excluded = true
	}
	if crosses {
		coverage.CrossesPeriodEnd++
	}
	if possible {
		coverage.PossiblyClipped++
		excluded = true
	}
	if excluded {
		coverage.ExcludedSessions++
	}
	return !excluded
}

func (builder *sessionOutcomeMetricBuilder) add(state *sessionOutcomeState, label sessionOutcome) error {
	builder.metrics.EligibleSessions++
	builder.spend.Add(&builder.spend, &state.spend)
	if label == outcomeAccepted {
		builder.metrics.AcceptedSessions++
	} else {
		builder.metrics.RejectedSessions++
		builder.rejected.Add(&builder.rejected, &state.spend)
	}
	return mergeSessionOutcomeRetries(&builder.metrics.Retries, state.retries)
}

func mergeSessionOutcomeRetries(target *SessionOutcomeRetryCoverage, source SessionOutcomeRetryCoverage) error {
	target.KnownRows += source.KnownRows
	target.MissingRows += source.MissingRows
	target.InvalidRows += source.InvalidRows
	if source.RecordedRetries == nil {
		return nil
	}
	if target.RecordedRetries == nil {
		target.RecordedRetries = new(uint64)
	}
	total, err := accounting.AddBounded(*target.RecordedRetries, *source.RecordedRetries)
	if err != nil {
		return errors.New("recorded gateway retry total exceeds the supported count bound")
	}
	*target.RecordedRetries = total
	return nil
}

func (builder *sessionOutcomeMetricBuilder) finish() SessionOutcomeMetrics {
	metrics := builder.metrics
	if metrics.EligibleSessions == 0 {
		return metrics
	}
	spend, rejected := costText(&builder.spend), costText(&builder.rejected)
	metrics.RecordedSpendUSD, metrics.NeverAcceptedSpendUSD = &spend, &rejected
	percent := new(big.Rat).SetFrac(
		new(big.Int).SetUint64(100*metrics.AcceptedSessions), new(big.Int).SetUint64(metrics.EligibleSessions))
	value, _ := percent.Float64()
	metrics.AcceptancePercent = &value
	if metrics.AcceptedSessions != 0 {
		value := sessionOutcomeRatioText(&builder.spend, metrics.AcceptedSessions)
		metrics.CostPerAcceptedSessionUSD = &value
	}
	return metrics
}

func sessionOutcomeRatioText(spend *big.Rat, accepted uint64) string {
	divisor := new(big.Rat).SetInt(new(big.Int).SetUint64(accepted))
	ratio := new(big.Rat).Quo(spend, divisor)
	if _, exact := ratio.FloatPrec(); exact {
		return costText(ratio)
	}
	// Only display is rounded. Preserve the source's decimal scale even for
	// tiny recorded amounts, adding twelve places for a repeating quotient.
	digits, _ := spend.FloatPrec()
	return strings.TrimRight(strings.TrimRight(ratio.FloatString(digits+12), "0"), ".")
}

func (builder *sessionOutcomeWindowBuilder) finish(aliases map[[32]byte]int, showHashes bool) SessionOutcomeWindow {
	builder.window.Cohort = builder.cohort.finish()
	builder.window.ExcludedOutcomes = builder.excluded.finish()
	builder.window.AllOutcomesFloor = builder.labeled.floor()
	if builder.window.Coverage.MissingOutcomes != 0 {
		text := costText(&builder.unlabeledKnown)
		builder.window.UnlabeledKnownSpendUSD = &text
	}
	ids := make([][32]byte, 0, len(builder.models))
	for id := range builder.models {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b [32]byte) int { return aliases[a] - aliases[b] })
	for _, id := range ids {
		model := SessionOutcomeModel{Alias: fmt.Sprintf("model-%d", aliases[id]), Metrics: builder.models[id].finish()}
		if showHashes {
			model.Hash = fmt.Sprintf("%x", id)
		}
		builder.window.Models = append(builder.window.Models, model)
	}
	if builder.mixed.metrics.EligibleSessions != 0 {
		builder.window.Models = append(builder.window.Models, SessionOutcomeModel{
			Alias: "mixed", Mixed: true, Metrics: builder.mixed.finish(),
		})
	}
	return builder.window
}
