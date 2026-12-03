// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package spend

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"time"

	"github.com/llm-measurement/fleetdiff/internal/reprice"
)

// Sorting uses a separate cap from the streaming importer. No content or raw
// identity is retained; only selected rows and one pre-period time per group.
const MaxCachePauseRows = 1_000_000

func finishSessionReview(path string, r SessionReport, states map[[32]byte]*sessionState, opts SessionOptions, cap *big.Rat, key, expected []byte) (SessionReport, error) {
	r = finishSessions(r, states, opts, cap)
	if !opts.CachePauses {
		return r, nil
	}
	var err error
	r.CachePauses, err = reviewCachePauses(path, r.Period, opts.CacheTTL, key, expected, states, opts.Top)
	if err != nil {
		return SessionReport{}, err
	}
	r.CachePauses.MostlySingletonSessions = r.Sessions > 0 && r.Singletons*2 > r.Sessions
	return r, nil
}

type CachePauseAmount struct {
	Rows           uint64 `json:"rows"`
	WriteTokens    uint64 `json:"write_tokens"`
	KnownWriteRows uint64 `json:"known_write_rows"`
	PricedRows     uint64 `json:"priced_rows"`
	UnpricedRows   uint64 `json:"unpriced_rows"`
	UnpricedTokens uint64 `json:"unpriced_write_tokens"`
	EstimatedUSD   string `json:"estimated_write_usd_subtotal"`
}

type CachePauseBucket struct {
	Name string `json:"name"`
	CachePauseAmount
}

type CachePauseDenominators struct {
	Rows                uint64  `json:"rows"`
	WriteTokens         uint64  `json:"known_write_tokens"`
	MissingWriteRows    uint64  `json:"missing_write_rows"`
	StoredZeroWriteRows uint64  `json:"stored_zero_write_rows"`
	InvalidWriteRows    uint64  `json:"invalid_write_rows"`
	InputTokens         uint64  `json:"known_input_tokens"`
	MissingInputRows    uint64  `json:"missing_input_rows"`
	InvalidInputRows    uint64  `json:"invalid_input_rows"`
	RecordedSpendUSD    *string `json:"recorded_spend_usd"`
	MissingSpendRows    uint64  `json:"missing_spend_rows"`
	InvalidSpendRows    uint64  `json:"invalid_spend_rows"`
}

type CachePauseEstimate struct {
	Rows          uint64  `json:"complete_catalog_priced_rows"`
	TotalUSD      string  `json:"estimated_total_usd"`
	PauseWriteUSD string  `json:"estimated_pause_write_usd"`
	SharePercent  *string `json:"pause_write_percent"`
}

type CachePauseReport struct {
	Schema                    string                 `json:"schema"`
	AssumedTTL                string                 `json:"assumed_cache_ttl"`
	SplitRows                 uint64                 `json:"rows_with_logged_ttl_split"`
	FallbackRows              uint64                 `json:"rows_using_assumed_ttl"`
	InvalidSplitRows          uint64                 `json:"invalid_or_incomplete_split_rows"`
	UnpricedModels            uint64                 `json:"unpriced_model_provider_pairs"`
	ClockAnchor               string                 `json:"clock_anchor"`
	CatalogDate               string                 `json:"catalog_date"`
	Denominators              CachePauseDenominators `json:"selected_model_call_denominators"`
	AfterPauses               CachePauseAmount       `json:"after_pauses"`
	SessionStart              CachePauseAmount       `json:"session_start_writes"`
	WithinTTL                 CachePauseAmount       `json:"within_ttl_writes"`
	GapClasses                []CachePauseBucket     `json:"gap_classes"`
	Providers                 []CachePauseBucket     `json:"after_pauses_by_provider"`
	Coverage                  []CachePauseBucket     `json:"excluded_rows"`
	WriteReportingUnavailable []CachePauseBucket     `json:"write_reporting_unavailable_by_provider"`
	TopSessions               []CachePauseBucket     `json:"top_sessions_by_pause_write_tokens"`
	MatchedEstimate           CachePauseEstimate     `json:"matched_estimate"`
	SkippedPredecessors       []CachePauseBucket     `json:"skipped_predecessor_rows"`
	MostlySingletonSessions   bool                   `json:"mostly_singleton_sessions"`
}

type pauseRow struct {
	group, session, model      [32]byte
	order                      int
	start                      time.Time
	write, input, read, output uint64
	writeOK, usageOK           bool
	split                      bool
	priced                     bool
	predecessor                pausePredecessorState
	write5m, write1h           uint64
	ttl                        string
	provider, exclusion        string
	catalog, price             *reprice.Price
}

type pauseAmount struct {
	CachePauseAmount
	cost big.Rat
}

type pauseReview struct {
	report                    CachePauseReport
	rows                      []pauseRow
	before                    map[[32]byte]time.Time
	prices                    map[string]*reprice.Price
	quotes                    map[pausePriceKey]*reprice.Price
	spend, total, pauseCost   big.Rat
	groups                    map[string]*pauseAmount
	unpricedModels            map[[32]byte]struct{}
	maxRows, maxContextGroups int
}

func newPauseReview(ttl string) (*pauseReview, error) {
	p, _, err := reprice.Bundled()
	if err != nil {
		return nil, err
	}
	r := &pauseReview{before: make(map[[32]byte]time.Time), prices: make(map[string]*reprice.Price), quotes: make(map[pausePriceKey]*reprice.Price), groups: make(map[string]*pauseAmount), unpricedModels: make(map[[32]byte]struct{}), maxRows: MaxCachePauseRows, maxContextGroups: MaxCachePauseRows}
	r.report = CachePauseReport{Schema: "fleetdiff.cache-pauses.v1", AssumedTTL: ttl, ClockAnchor: "request-start to previous request-start", CatalogDate: p.Date}
	for i := range p.Models {
		r.prices[p.Models[i].ID] = &p.Models[i]
	}
	return r, nil
}

func reviewCachePauses(path string, p Period, ttl string, key, expected []byte, states map[[32]byte]*sessionState, top int) (*CachePauseReport, error) {
	read := func(visit func(Row) error) error { return ReadCachePauses(path, visit) }
	return reviewCachePauseSource(read, p, ttl, key, expected, states, top)
}

func reviewCachePauseSource(read func(func(Row) error) error, p Period, ttl string, key, expected []byte, states map[[32]byte]*sessionState, top int) (*CachePauseReport, error) {
	if ttl == "" {
		ttl = "5m"
	}
	if ttl != "5m" && ttl != "1h" {
		return nil, errors.New("cache-ttl must be 5m or 1h")
	}
	r, err := newPauseReview(ttl)
	if err != nil {
		return nil, err
	}
	digest := sha256.New()
	details := sha256.New()
	enc := json.NewEncoder(digest)
	full := json.NewEncoder(details)
	err = read(func(row Row) error {
		if err := full.Encode(row.Values); err != nil {
			return errors.New("cannot verify cache-pause details")
		}
		base := maps.Clone(row.Values)
		delete(base, "cache_write_5m_input_tokens")
		delete(base, "cache_write_1h_input_tokens")
		if err := enc.Encode(base); err != nil {
			return errors.New("cannot verify cache-pause input")
		}
		return r.collect(row, p, key)
	})
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(expected, digest.Sum(nil)) {
		return nil, errors.New("spend file changed while reading; retry with a stable export")
	}
	verified := sha256.New()
	verifyEncoder := json.NewEncoder(verified)
	if err := read(func(row Row) error { return verifyEncoder.Encode(row.Values) }); err != nil {
		return nil, err
	}
	if !bytes.Equal(details.Sum(nil), verified.Sum(nil)) {
		return nil, errors.New("spend file changed while reading cache-pause details; retry with a stable export")
	}
	if err := r.classify(states); err != nil {
		return nil, err
	}
	return r.finish(top), nil
}

func (r *pauseReview) collect(row Row, p Period, key []byte) error {
	v := row.Values
	t, err := timestamp(v["startTime"])
	if err != nil || !t.Before(p.End) {
		return err
	}
	x := pauseRow{start: t, provider: pauseProvider(v["custom_llm_provider"]), predecessor: pausePredecessor(v)}
	// JSON marshaling slices of strings has no unsupported value or error path.
	parts, _ := json.Marshal([]string{v["session_id"], v["model"], v["custom_llm_provider"]})
	x.group = requestDigest(key, "cache-pause/group\x00"+string(parts))
	// This has the same infallible strings-only shape as the group identity.
	modelParts, _ := json.Marshal([]string{v["model"], v["custom_llm_provider"]})
	x.model = requestDigest(key, "cache-pause/model\x00"+string(modelParts))
	x.session = requestDigest(key, "session-budget/session\x00"+v["session_id"])
	x.order = row.Number
	if t.Before(p.Start) {
		if x.predecessor != pauseProcessed {
			x.write, x.writeOK = pauseNumber(v["cache_write_input_tokens"])
			return r.add("predecessor/before_period/"+x.predecessor.label(), x)
		}
		if v["session_id"] == "" || v["model"] == "" {
			return nil
		}
		if _, exists := r.before[x.group]; !exists && len(r.before) >= r.maxContextGroups {
			return fmt.Errorf("cache-pause context exceeds %d groups; export a shorter period with predecessors", r.maxContextGroups)
		}
		if t.After(r.before[x.group]) {
			r.before[x.group] = t
		}
		return nil
	}
	if len(r.rows) >= r.maxRows {
		return fmt.Errorf("cache-pause review exceeds %d selected rows; select a shorter period", r.maxRows)
	}
	if err := r.observe(row, &x); err != nil {
		return err
	}
	r.rows = append(r.rows, x)
	return nil
}

func (r *pauseReview) classify(states map[[32]byte]*sessionState) error {
	slices.SortFunc(r.rows, func(a, b pauseRow) int {
		if c := bytes.Compare(a.group[:], b.group[:]); c != 0 {
			return c
		}
		if c := a.start.Compare(b.start); c != 0 {
			return c
		}
		// Equal starts have no observed ordering; retain the export's order,
		// as in calibration, independently of the private hashing secret.
		return a.order - b.order
	})
	for _, x := range r.rows {
		previous := r.before[x.group]
		if x.predecessor == pauseProcessed {
			r.before[x.group] = x.start
		} else if err := r.add("predecessor/selected_period/"+x.predecessor.label(), x); err != nil {
			return err
		}
		if x.exclusion != "" {
			if err := r.add("excluded/"+x.exclusion, x); err != nil {
				return err
			}
			continue
		}
		if err := r.classifyParts(x, previous, states); err != nil {
			return err
		}
	}
	return nil
}

func (r *pauseReview) addPauseGroups(x pauseRow, gap, ttl time.Duration, states map[[32]byte]*sessionState) error {
	index := 3
	for i, upper := range []time.Duration{2 * ttl, 6 * ttl, 12 * ttl} {
		if gap <= upper {
			index = i
			break
		}
	}
	for _, name := range []string{pauseGapKey(x.ttl, index), "provider/" + x.provider} {
		if err := r.add(name, x); err != nil {
			return err
		}
	}
	if s := states[x.session]; s != nil {
		return r.add("session/"+s.Alias, x)
	}
	return nil
}

func pauseGapKey(ttl string, index int) string {
	return fmt.Sprintf("gap/%s/%d", ttl, index)
}
