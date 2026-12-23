// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestRootHelpNamesAgentGatewaySources(t *testing.T) {
	var out, errs bytes.Buffer
	if code := Run([]string{"--help"}, &out, &errs); code != 0 || errs.Len() != 0 {
		t.Fatalf("help failed: code=%d errors=%s", code, &errs)
	}
	for _, option := range []string{
		"--agentgateway-db", "--agentgateway-sqlite", "--agentgateway-spend",
	} {
		if !strings.Contains(out.String(), option) {
			t.Errorf("root help omits the supported source %s", option)
		}
	}
}
