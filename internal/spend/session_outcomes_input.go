// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package spend

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"math/big"
	"os"
	"strconv"
	"time"

	"github.com/llm-measurement/fleetdiff/internal/accounting"
)

const maxSessionOutcomeWindows = 2

type sessionOutcomeState struct {
	first, last, end                time.Time
	spend                           big.Rat
	missingSpend, invalidSpend      bool
	zeroSpendRows                   uint64
	model                           [32]byte
	modelKnown, mixed, missingModel bool
	intersections                   uint8
	retries                         SessionOutcomeRetryCoverage
}

type sessionOutcomeInput struct {
	labels             sessionOutcomeLabels
	states             map[[32]byte]*sessionOutcomeState
	models             map[[32]byte]int
	first, last        time.Time
	rows, unattributed uint64
	sourceInfo         os.FileInfo
	sourceDigest       [32]byte
	periods            []Period
	verified           bool
}

func collectSessionOutcomeInput(
	path string, opts SessionOutcomeOptions, key []byte, periods []Period,
) (*sessionOutcomeInput, error) {
	if len(periods) < 1 || len(periods) > maxSessionOutcomeWindows {
		return nil, errors.New("session outcomes require one or two selected periods")
	}
	labels, err := readSessionOutcomeLabels(opts.OutcomesPath, key)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errSpendFile
	}
	input := &sessionOutcomeInput{
		labels: labels, sourceInfo: info,
		states: make(map[[32]byte]*sessionOutcomeState), models: make(map[[32]byte]int),
		periods: append([]Period(nil), periods...),
	}
	digest := sha256.New()
	encoder := json.NewEncoder(digest)
	var requests requestDigests
	err = readSpend(path, func(row Row) error {
		if err := encoder.Encode(row.Values); err != nil {
			return err
		}
		if row.Values["request_id"] == "" {
			return errors.New("each request-level row needs a nonempty request_id")
		}
		requests.add(requestDigest(key, row.Values["request_id"]))
		return input.add(row, opts, key)
	}, spendReadOptions{sessionOutcomes: true})
	if err != nil {
		return nil, err
	}
	if requests.duplicated() {
		return nil, errors.New("duplicate request_id; export unique request-level rows")
	}
	input.sourceDigest = [32]byte(digest.Sum(nil))
	return input, nil
}

func (input *sessionOutcomeInput) add(row Row, opts SessionOutcomeOptions, key []byte) error {
	input.verified = false
	start, end, err := sessionOutcomeTimes(row, opts.Now)
	if err != nil {
		return err
	}
	input.rows++
	if input.first.IsZero() || start.Before(input.first) {
		input.first = start
	}
	if input.last.IsZero() || start.After(input.last) {
		input.last = start
	}
	if row.Values["session_id"] == "" {
		input.unattributed++
		return nil
	}
	id := sessionOutcomeID(key, row.Values["session_id"])
	state := input.states[id]
	if state == nil {
		if len(input.states) >= MaxSessions {
			return errors.New("session outcomes exceed 250,000 sessions; export a smaller context interval")
		}
		state = &sessionOutcomeState{first: start, last: start, end: end}
		input.states[id] = state
	}
	state.observeInterval(start, end, input.periods)
	state.addSpend(row.Values["spend"])
	if err := input.addModel(state, row.Values["model"], key); err != nil {
		return err
	}
	return state.addRetry(row.Values["gateway_retry_count"], opts.Source)
}

func (state *sessionOutcomeState) observeInterval(start, end time.Time, periods []Period) {
	if start.Before(state.first) {
		state.first = start
	}
	if start.After(state.last) {
		state.last = start
	}
	if end.After(state.end) {
		state.end = end
	}
	for index, period := range periods {
		// Test each recorded request, not the session's envelope: an idle gap
		// between calls is not evidence of activity inside the selected period.
		if period.contains(start) || start.Before(period.Start) && end.After(period.Start) {
			state.intersections |= uint8(1) << index
		}
	}
}

func sessionOutcomeTimes(row Row, now time.Time) (time.Time, time.Time, error) {
	start, err := timestamp(row.Values["startTime"])
	if err != nil {
		return start, time.Time{}, err
	}
	end := start
	if row.Values["endTime"] != "" {
		end, err = timestamp(row.Values["endTime"])
		if err != nil {
			return start, end, err
		}
	}
	if end.Before(start) || end.After(now) || start.After(now) {
		return start, end, errors.New("records have unfinished or invalid times; export completed requests")
	}
	return start, end, nil
}

func (state *sessionOutcomeState) addSpend(text string) {
	if text == "" {
		state.missingSpend = true
		return
	}
	amount, valid := costValue(text)
	if !valid {
		state.invalidSpend = true
		return
	}
	state.spend.Add(&state.spend, amount)
	if amount.Sign() == 0 {
		state.zeroSpendRows++
	}
}

func (input *sessionOutcomeInput) addModel(state *sessionOutcomeState, model string, key []byte) error {
	if model == "" {
		state.missingModel = true
		return nil
	}
	id := requestDigest(key, "session-outcomes/model\x00"+model)
	if _, known := input.models[id]; !known {
		if len(input.models) >= MaxModels {
			return errors.New("session outcomes exceed 128 recorded models; export a smaller context interval")
		}
		input.models[id] = len(input.models) + 1
	}
	if state.modelKnown && state.model != id {
		state.mixed = true
	}
	state.model, state.modelKnown = id, true
	return nil
}

func (state *sessionOutcomeState) addRetry(text, source string) error {
	if source != "agentgateway" || text == "" {
		state.retries.MissingRows++
		return nil
	}
	count, err := strconv.ParseUint(text, 10, 63)
	if err != nil {
		state.retries.InvalidRows++
		return nil
	}
	if state.retries.RecordedRetries == nil {
		state.retries.RecordedRetries = new(uint64)
	}
	total, err := accounting.AddBounded(*state.retries.RecordedRetries, count)
	if err != nil {
		return errors.New("recorded gateway retry total exceeds the supported count bound")
	}
	*state.retries.RecordedRetries = total
	state.retries.KnownRows++
	return nil
}

func (input *sessionOutcomeInput) validate(path, outcomesPath string, key []byte) error {
	input.verified = false
	digest := sha256.New()
	encoder := json.NewEncoder(digest)
	err := readSpend(path, func(row Row) error {
		return encoder.Encode(row.Values)
	}, spendReadOptions{sessionOutcomes: true})
	if err != nil {
		return err
	}
	if input.sourceDigest != [32]byte(digest.Sum(nil)) {
		return errSessionSourceChanged
	}
	labels, err := readSessionOutcomeLabels(outcomesPath, key)
	if err != nil {
		return err
	}
	if labels.digest != input.labels.digest || !sameSessionOutcomeFile(input.labels.info, labels.info) {
		return errSessionOutcomesChanged
	}
	// Recheck both public paths after both replays, including replacement of a
	// path while its previously opened descriptor was being validated.
	if !sessionOutcomePathUnchanged(path, input.sourceInfo) {
		return errSessionSourceChanged
	}
	if !sessionOutcomePathUnchanged(outcomesPath, input.labels.info) {
		return errSessionOutcomesChanged
	}
	input.verified = true
	return nil
}

func sessionOutcomePathUnchanged(path string, before os.FileInfo) bool {
	after, err := os.Lstat(path)
	return err == nil && sameSessionOutcomeFile(before, after)
}
