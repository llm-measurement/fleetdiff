// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package cli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestReleaseBinaryAgentGatewaySample(t *testing.T) {
	binary := os.Getenv("FLEETDIFF_RELEASE_BINARY")
	if binary == "" {
		t.Skip("set FLEETDIFF_RELEASE_BINARY to test the packaged binary")
	}
	binary, err := filepath.Abs(binary)
	if err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{"sqlite3", "python3"} {
		if _, err := exec.LookPath(required); err != nil {
			t.Fatalf("packaged agentgateway sample requires %s; skips do not qualify it", required)
		}
	}
	// Reuse the exact row, snapshot, README and report checks against the archive's executable.
	runner := `import sys, unittest
suite = unittest.defaultTestLoader.discover("examples/litellm-spend", pattern="test_agentgateway_sample.py")
result = unittest.TextTestRunner(verbosity=2).run(suite)
sys.exit(not (result.wasSuccessful() and result.testsRun > 0 and not result.skipped))
`
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "-B", "-c", runner)
	cmd.Dir = "../.."
	cmd.Env = append(os.Environ(), "FLEETDIFF_RELEASE_BINARY="+binary)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("packaged agentgateway sample failed: %v\n%s", err, output)
	}
	t.Logf("%s", output)
}
