// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package spend

import (
	"errors"
	"time"
)

// SessionOutcomeOptions selects explicit completed windows in a local context export.
type SessionOutcomeOptions struct {
	OutcomesPath, Period, BeforePeriod, AfterPeriod, SecretEnv, Source string
	ShowHashes                                                         bool
	Now                                                                time.Time
	BoundaryWindow                                                     time.Duration
}

// SessionOutcomeReport describes recorded session costs, not billing or causal quality.
type SessionOutcomeReport struct {
	Schema                string                 `json:"schema"`
	Source                string                 `json:"source"`
	Grouping              string                 `json:"grouping"`
	Hashing               string                 `json:"hashing"`
	ExportCompleteness    string                 `json:"export_completeness"`
	BoundaryWindowSeconds float64                `json:"boundary_window_seconds"`
	Rows                  uint64                 `json:"rows"`
	Outcomes              uint64                 `json:"outcomes"`
	UnmatchedOutcomes     uint64                 `json:"unmatched_outcomes"`
	UnattributedRows      uint64                 `json:"unattributed_rows"`
	Windows               []SessionOutcomeWindow `json:"windows"`
}

// SessionOutcomeWindow owns sessions whose first observed call starts in Period.
type SessionOutcomeWindow struct {
	Period                 Period                   `json:"period"`
	Coverage               SessionOutcomeCoverage   `json:"coverage"`
	Cohort                 SessionOutcomeMetrics    `json:"cohort"`
	ExcludedOutcomes       SessionOutcomePopulation `json:"excluded_outcomes"`
	AllOutcomesFloor       *SessionOutcomeCostFloor `json:"all_outcomes_floor"`
	UnlabeledKnownSpendUSD *string                  `json:"unlabeled_known_spend_usd"`
	UnlabeledMissingSpend  uint64                   `json:"unlabeled_missing_spend_sessions"`
	UnlabeledInvalidSpend  uint64                   `json:"unlabeled_invalid_spend_sessions"`
	Models                 []SessionOutcomeModel    `json:"models"`
}

// SessionOutcomePopulation retains known spend even when a session is excluded.
// It includes only outcome-labeled sessions owned by the selected period.
type SessionOutcomePopulation struct {
	AcceptedSessions uint64  `json:"accepted_sessions"`
	RejectedSessions uint64  `json:"rejected_sessions"`
	MissingSpend     uint64  `json:"missing_spend_sessions"`
	InvalidSpend     uint64  `json:"invalid_spend_sessions"`
	KnownSpendUSD    *string `json:"known_spend_usd"`
}

// SessionOutcomeCostFloor divides all known outcome-labeled spend by all accepted
// sessions, including excluded sessions. It is not an estimate of missing cost.
type SessionOutcomeCostFloor struct {
	Population                SessionOutcomePopulation `json:"population"`
	CostPerAcceptedAtLeastUSD *string                  `json:"cost_per_accepted_at_least_usd"`
}

// SessionOutcomeCoverage contains marginal session counts; reasons can overlap.
type SessionOutcomeCoverage struct {
	Sessions         uint64 `json:"sessions"`
	ExcludedSessions uint64 `json:"excluded_sessions"`
	MissingOutcomes  uint64 `json:"missing_outcomes"`
	MissingSpend     uint64 `json:"missing_spend"`
	InvalidSpend     uint64 `json:"invalid_spend"`
	CrossesPeriodEnd uint64 `json:"crosses_period_end"`
	NearExportEnd    uint64 `json:"near_export_end"`
	// UnownedClipped counts intersecting sessions first observed outside this window.
	UnownedClipped       uint64 `json:"unowned_clipped"`
	PossiblyClipped      uint64 `json:"possibly_clipped"`
	MissingModelSessions uint64 `json:"missing_model_sessions"`
	ZeroSpendRows        uint64 `json:"zero_spend_rows"`
}

// SessionOutcomeMetrics uses one eligible cohort for every headline metric.
// Money is nil for an empty cohort; the ratio is also nil without acceptances.
type SessionOutcomeMetrics struct {
	EligibleSessions          uint64                      `json:"eligible_sessions"`
	AcceptedSessions          uint64                      `json:"accepted_sessions"`
	RejectedSessions          uint64                      `json:"rejected_sessions"`
	RecordedSpendUSD          *string                     `json:"recorded_spend_usd"`
	NeverAcceptedSpendUSD     *string                     `json:"never_accepted_spend_usd"`
	CostPerAcceptedSessionUSD *string                     `json:"cost_per_accepted_session_usd"`
	AcceptancePercent         *float64                    `json:"acceptance_percent"`
	Retries                   SessionOutcomeRetryCoverage `json:"retries"`
}

// SessionOutcomeModel is a uniform recorded model or the mixed/unknown bucket.
type SessionOutcomeModel struct {
	Alias   string                `json:"alias"`
	Hash    string                `json:"hash,omitempty"`
	Mixed   bool                  `json:"mixed"`
	Metrics SessionOutcomeMetrics `json:"metrics"`
}

// SessionOutcomeRetryCoverage counts recorded gateway counters, never inferred attempts.
// RecordedRetries is a partial sum over KnownRows, nil when none are known.
type SessionOutcomeRetryCoverage struct {
	KnownRows       uint64  `json:"known_rows"`
	MissingRows     uint64  `json:"missing_rows"`
	InvalidRows     uint64  `json:"invalid_rows"`
	RecordedRetries *uint64 `json:"recorded_retries"`
}

// ReviewSessionOutcomes requires a local, context-bearing LiteLLM or agentgateway
// canonical export. It neither connects to a database nor reprices recorded spend.
func ReviewSessionOutcomes(path string, opts SessionOutcomeOptions) (SessionOutcomeReport, error) {
	opts, periods, err := sessionOutcomePeriods(opts)
	if err != nil {
		return SessionOutcomeReport{}, err
	}
	key, mode, err := secret(opts.SecretEnv)
	if err != nil {
		return SessionOutcomeReport{}, err
	}
	defer clear(key)
	input, err := collectSessionOutcomeInput(path, opts, key, periods)
	if err != nil {
		return SessionOutcomeReport{}, err
	}
	if err := input.validate(path, opts.OutcomesPath, key); err != nil {
		return SessionOutcomeReport{}, err
	}
	return input.report(opts, mode)
}

func sessionOutcomePeriods(opts SessionOutcomeOptions) (SessionOutcomeOptions, []Period, error) {
	if opts.Source != "litellm" && opts.Source != "agentgateway" {
		return opts, nil, errors.New("session outcomes require source litellm or agentgateway")
	}
	if opts.OutcomesPath == "" {
		return opts, nil, errors.New("session outcomes require an outcomes CSV")
	}
	if opts.Now.IsZero() {
		opts.Now = time.Now().UTC()
	}
	if opts.BoundaryWindow == 0 {
		opts.BoundaryWindow = time.Hour
	}
	if opts.BoundaryWindow < time.Second || opts.BoundaryWindow > 365*24*time.Hour {
		return opts, nil, errors.New("session boundary window must be between 1s and 8760h")
	}
	if opts.Period == "" {
		return sessionOutcomePair(opts)
	}
	if opts.BeforePeriod != "" || opts.AfterPeriod != "" {
		return opts, nil, errors.New("supply one period or a before/after pair, not both")
	}
	period, err := ParsePeriod(opts.Period)
	if err != nil {
		return opts, nil, err
	}
	if period.End.After(opts.Now) {
		return opts, nil, errors.New("select a completed period ending before now")
	}
	return opts, []Period{period}, nil
}

func sessionOutcomePair(opts SessionOutcomeOptions) (SessionOutcomeOptions, []Period, error) {
	if opts.BeforePeriod == "" || opts.AfterPeriod == "" {
		return opts, nil, errors.New("session outcomes require one explicit period or two explicit periods")
	}
	before, after, err := selectPeriods(opts.BeforePeriod, opts.AfterPeriod, time.Time{}, time.Time{}, opts.Now)
	if err != nil {
		return opts, nil, err
	}
	return opts, []Period{before, after}, nil
}
