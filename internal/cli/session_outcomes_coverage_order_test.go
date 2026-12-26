// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package cli

import (
	"strings"
	"testing"
)

func TestSessionOutcomeCLIFloorImmediatelyFollowsHeadlineBothSources(t *testing.T) {
	for _, source := range []string{"litellm", "agentgateway"} {
		t.Run(source, func(t *testing.T) {
			path, outcomes := sessionOutcomeFloorCLIFixture(t, "2")
			text := string(sessionOutcomePopulationCLIOutput(t, source, path, outcomes, "text"))
			want := "Cost per accepted session, including exclusions: at least $0.666666 " +
				"(known spend on every outcome-labeled session / all accepted sessions)."
			lines := strings.Split(text, "\n")
			headline := -1
			for index, line := range lines {
				if strings.HasPrefix(strings.TrimSpace(line), "Cost per accepted session:") {
					headline = index
					break
				}
			}
			if headline < 0 || headline+1 >= len(lines) {
				t.Fatal("missing window headline")
			}
			if strings.TrimSpace(lines[headline+1]) != want {
				t.Error("the unchanged six-place cost floor must be the next line after the window headline")
			}
			if strings.Count(text, want) != 1 {
				t.Error("the window cost floor must appear exactly once")
			}
			floor, coverage := strings.Index(text, want), strings.Index(text, "Coverage and exclusions")
			if floor < 0 || coverage < 0 || floor >= coverage {
				t.Error("the cost floor must precede coverage and population details")
			}
		})
	}
}
