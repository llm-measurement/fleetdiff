// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package cli

import "github.com/llm-measurement/fleetdiff/internal/spend"

type sessionOutcomeMoneyText struct {
	costPerAccepted, recordedSpend, neverAccepted string
}

func sessionOutcomeCohortMoney(windows []spend.SessionOutcomeWindow) []sessionOutcomeMoneyText {
	metrics := make([]spend.SessionOutcomeMetrics, len(windows))
	for index, window := range windows {
		metrics[index] = window.Cohort
	}
	return sessionOutcomeComparedMoney(metrics)
}

func sessionOutcomeModelMoney(windows []spend.SessionOutcomeWindow) map[string][]sessionOutcomeMoneyText {
	var metrics []spend.SessionOutcomeMetrics
	for _, window := range windows {
		for _, model := range window.Models {
			metrics = append(metrics, model.Metrics)
		}
	}
	values := sessionOutcomeComparedMoney(metrics)
	formatted := make(map[string][]sessionOutcomeMoneyText)
	position := 0
	for index, window := range windows {
		for _, model := range window.Models {
			if formatted[model.Alias] == nil {
				formatted[model.Alias] = make([]sessionOutcomeMoneyText, len(windows))
			}
			formatted[model.Alias][index] = values[position]
			position++
		}
	}
	return formatted
}

func sessionOutcomeComparedMoney(metrics []spend.SessionOutcomeMetrics) []sessionOutcomeMoneyText {
	costs := make([]*string, len(metrics))
	spends := make([]*string, len(metrics))
	rejected := make([]*string, len(metrics))
	for index, cohort := range metrics {
		costs[index], spends[index] = cohort.CostPerAcceptedSessionUSD, cohort.RecordedSpendUSD
		rejected[index] = cohort.NeverAcceptedSpendUSD
	}
	costText := sessionOutcomeComparedUSD(costs)
	spendText := sessionOutcomeComparedUSD(spends)
	rejectedText := sessionOutcomeComparedUSD(rejected)
	formatted := make([]sessionOutcomeMoneyText, len(metrics))
	for index := range metrics {
		formatted[index] = sessionOutcomeMoneyText{costText[index], spendText[index], rejectedText[index]}
	}
	return formatted
}

func sessionOutcomeComparedUSD(values []*string) []string {
	var present []string
	var positions []int
	for index, value := range values {
		if value != nil {
			present, positions = append(present, *value), append(positions, index)
		}
	}
	formatted := usdCompared(present...)
	result := make([]string, len(values))
	for index, position := range positions {
		result[position] = formatted[index]
	}
	return result
}
