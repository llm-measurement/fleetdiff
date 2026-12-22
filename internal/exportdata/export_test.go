// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package exportdata

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestSourceError(t *testing.T) {
	for _, original := range []Failure{ErrCredentials, ErrSchema, ErrDatabase} {
		for _, source := range []string{"", "litellm", "agentgateway"} {
			err := SourceError(source, fmt.Errorf("PRIVATE_SECRET: %w", original))
			if !errors.Is(err, original) {
				t.Fatal("failure classification changed")
			}
			if source == "agentgateway" {
				var failure Failure
				if !errors.As(err, &failure) || strings.Contains(err.Error(), "PRIVATE_SECRET") || strings.Contains(err.Error(), "LiteLLM") || !strings.Contains(err.Error(), "agentgateway") {
					t.Fatalf("unsafe or wrong source mapping: %v", err)
				}
			} else if !strings.Contains(err.Error(), original.Error()) {
				t.Fatal("existing source message changed")
			}
		}
	}
	if SourceError("agentgateway", nil) != nil {
		t.Fatal("nil error changed")
	}
	if err := SourceError("agentgateway", ErrInterrupted); err != ErrInterrupted {
		t.Fatal("unrelated failure changed")
	}
	if !errors.Is(ErrSQLiteSnapshot, ErrConfiguration) {
		t.Fatal("snapshot failure lost configuration classification")
	}
}
