// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package cli

import (
	"errors"
	"flag"
	"io"
	"strings"
	"time"

	"github.com/llm-measurement/fleetdiff/internal/spend"
)

const sessionOutcomesHelp = `Review recorded cost per accepted session from local exports.

  fleetdiff investigate --litellm-spend FILE --session-outcomes outcomes.csv --period PERIOD
  fleetdiff investigate --agentgateway-spend FILE --session-outcomes outcomes.csv --period PERIOD
  fleetdiff investigate --litellm-spend FILE --session-outcomes outcomes.csv \
    --before-period PERIOD --after-period PERIOD

Choose exactly one local spend source. Both sources support one or two periods.
Outcomes CSV columns: session_id,outcome; outcome is accepted or rejected.
Periods are UTC dates or RFC3339 start/end intervals. Two periods must have
equal durations, not overlap, and end before now.

Options:
  --format text|json                Default text
  --hash-secret-env NAME            Existing secret for repeat comparisons
  --show-hashes                     Include pseudonymous, linkable hashes
  --session-counter-window DURATION File-edge warning window (default 1h; not a session timeout)
  --help                           Show this help

Supply context-bearing exports with rows before and after the selected periods.
Direct database/SQLite mode and other investigation options are not supported.
Export completeness remains unknown, even when no edge warning is present.
`

type sessionOutcomeFlags struct {
	path, format string
	options      spend.SessionOutcomeOptions
}

func sessionOutcomesCommand(args []string) bool {
	if len(args) == 0 || args[0] != "investigate" {
		return false
	}
	flags := sessionOutcomeDispatchFlags()
	err := flags.Parse(args[1:])
	if err != nil && err.Error() == "flag needs an argument: -session-outcomes" {
		return true
	}
	selected := false
	flags.Visit(func(option *flag.Flag) { selected = selected || option.Name == "session-outcomes" })
	return selected
}

func sessionOutcomeDispatchFlags() *flag.FlagSet {
	flags := flag.NewFlagSet("investigate", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	// Mirror option arity only. Existing handlers retain validation and errors;
	// the standard parser preserves value arguments and positional/-- boundaries.
	for _, name := range []string{
		"session-outcomes", "before", "after", "expected", "format", "before-window", "after-window", "top", "flag-share",
		"litellm-spend", "langfuse-export", "langfuse-tag", "litellm-daily-spend", "provider-daily-counts",
		"provider-model-map", "provider-counts-contract", "before-period", "after-period", "group-by", "agent-source",
		"agent-tag-prefix", "rank-by", "hash-secret-env", "period", "session-budget-usd", "session-counter-window",
		"cache-ttl", "routing-by", "scope-route", "scope-agent", "database-url-file", "keep-export",
		"agentgateway-spend", "agentgateway-sqlite",
	} {
		flags.String(name, "", "")
	}
	for _, name := range []string{
		"allow-partial", "show-hashes", "cache-pauses", "routing-audit", "show-labels", "acknowledge-sensitive-labels",
		"litellm-db", "agentgateway-db", "daily", "routing-details", "usage-details", "request-tags",
	} {
		flags.Bool(name, false, "")
	}
	return flags
}

func parseSessionOutcomeFlags(args []string, now time.Time) (sessionOutcomeFlags, error) {
	config := sessionOutcomeFlags{
		format: "text", options: spend.SessionOutcomeOptions{Now: now, BoundaryWindow: time.Hour},
	}
	if len(args) == 0 || args[0] != "investigate" {
		return config, errors.New("session-outcomes requires investigate")
	}
	flags := flag.NewFlagSet("session-outcomes", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var litellm, gateway string
	seen := make(map[string]bool)
	for _, option := range []struct {
		name   string
		target *string
	}{
		{"session-outcomes", &config.options.OutcomesPath}, {"litellm-spend", &litellm},
		{"agentgateway-spend", &gateway}, {"period", &config.options.Period},
		{"before-period", &config.options.BeforePeriod}, {"after-period", &config.options.AfterPeriod},
		{"format", &config.format}, {"hash-secret-env", &config.options.SecretEnv},
	} {
		flags.Func(option.name, "", func(value string) error {
			if seen[option.name] || strings.TrimSpace(value) == "" || strings.HasPrefix(value, "-") {
				return errors.New("empty or repeated session outcome option")
			}
			seen[option.name], *option.target = true, value
			return nil
		})
	}
	flags.BoolVar(&config.options.ShowHashes, "show-hashes", false, "")
	flags.DurationVar(&config.options.BoundaryWindow, "session-counter-window", time.Hour, "")
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return config, flag.ErrHelp
		}
		return config, errors.New("invalid session-outcomes options; " +
			"use only local spend, outcome, period, format and hash options; run with --help")
	}
	if flags.NArg() != 0 || config.options.OutcomesPath == "" || (litellm == "") == (gateway == "") {
		return config, errors.New("session-outcomes requires an outcomes CSV and exactly one local " +
			"--litellm-spend or --agentgateway-spend file; database/SQLite mode is not supported")
	}
	config.path, config.options.Source = litellm, "litellm"
	if gateway != "" {
		config.path, config.options.Source = gateway, "agentgateway"
	}
	return config, config.validate()
}

func (config sessionOutcomeFlags) validate() error {
	if config.format != "text" && config.format != "json" {
		return errors.New("session-outcomes format must be text or json")
	}
	if config.options.BoundaryWindow < time.Second || config.options.BoundaryWindow > 8760*time.Hour {
		return errors.New("session-counter-window must be between 1s and 8760h; it describes possible file-edge clipping")
	}
	return validateSessionOutcomePeriods(config.options)
}

func validateSessionOutcomePeriods(options spend.SessionOutcomeOptions) error {
	if options.Period != "" {
		if options.BeforePeriod != "" || options.AfterPeriod != "" {
			return errors.New("choose --period or both --before-period and --after-period, not both forms")
		}
		period, err := spend.ParsePeriod(options.Period)
		if err != nil {
			return err
		}
		if period.End.After(options.Now) {
			return errors.New("select a completed period ending before now")
		}
		return nil
	}
	if options.BeforePeriod == "" || options.AfterPeriod == "" {
		return errors.New("session-outcomes requires --period or both --before-period and --after-period")
	}
	_, _, _, err := databaseInvestigationPeriods(options.BeforePeriod, options.AfterPeriod, options.Now)
	return err
}
