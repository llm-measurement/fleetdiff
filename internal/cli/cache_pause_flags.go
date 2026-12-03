// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package cli

import "errors"

func validateCachePauseFlags(enabled bool, ttl string, ttlSet, database bool) error {
	if ttlSet && (!enabled || ttl != "5m" && ttl != "1h") {
		return errors.New("cache-ttl must be 5m or 1h and requires cache-pauses")
	}
	if enabled && database {
		return errors.New("cache-pauses requires a local litellm-spend file with predecessor context; database mode is not supported")
	}
	return nil
}
