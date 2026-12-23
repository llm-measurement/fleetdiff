// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package scripts

import (
	"os"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestPublicInstallWorkflowBoundary(t *testing.T) {
	data, err := os.ReadFile("../.github/workflows/public-install.yml")
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		On          map[string]any    `yaml:"on"`
		Permissions map[string]string `yaml:"permissions"`
		Jobs        map[string]struct {
			Runner      string            `yaml:"runs-on"`
			Timeout     int               `yaml:"timeout-minutes"`
			Permissions map[string]string `yaml:"permissions"`
			Env         map[string]string `yaml:"env"`
			Steps       []struct {
				Name string `yaml:"name"`
				Run  string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &workflow); err != nil {
		t.Fatal(err)
	}
	if len(workflow.On) != 1 || workflow.On["workflow_dispatch"] == nil {
		t.Fatal("outsider verification must be explicitly dispatched after publication")
	}
	if len(workflow.Permissions) != 1 || workflow.Permissions["contents"] != "read" {
		t.Fatal("outsider verification must have no publication or settings rights")
	}
	job := workflow.Jobs["verify"]
	if len(workflow.Jobs) != 1 || job.Runner != "ubuntu-24.04" || job.Timeout != 45 {
		t.Fatal("outsider must remain one bounded hosted Linux job")
	}
	for capability, access := range job.Permissions {
		if capability != "contents" || access != "read" {
			t.Fatal("outsider job must not override read-only repository access")
		}
	}
	for key, suffix := range map[string]string{
		"GH_CONFIG_DIR": "outsider-gh", "DOCKER_CONFIG": "outsider-docker",
		"GOCACHE": "outsider-go", "GOMODCACHE": "outsider-mod",
	} {
		if job.Env[key] != "${{ github.workspace }}/.cache/"+suffix {
			t.Errorf("%s must use its own fresh outsider directory", key)
		}
	}
	for _, key := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
		if value, present := job.Env[key]; !present || value != "" {
			t.Errorf("%s must be empty for anonymous installation", key)
		}
	}
	want := map[string][]string{
		"Clone the public release anonymously":                       {"credential.helper=", "--depth 1 --branch", "https://github.com/llm-measurement/fleetdiff.git", `test "$(git -C source rev-parse HEAD)" = "$EXPECTED_COMMIT"`},
		"Follow the literal README installer":                        {"source/README.md", "bash -euo pipefail ../run/readme-install.sh", "FLEETDIFF_RELEASE_BINARY="},
		"Follow the README synthetic example":                        {"source/README.md", "bash -euo pipefail ../run/readme-example.sh", "cmp examples/agentgateway/expected-user.txt"},
		"Verify commands from the installed published binary":        {"^TestReleaseBinary"},
		"Verify pinned database export through the installed binary": {"docker pull", "examples/litellm-spend"},
	}
	for _, step := range job.Steps {
		if strings.Contains(step.Run, "${{") {
			t.Errorf("%s interpolates workflow input into shell code", step.Name)
		}
		for _, fragment := range want[step.Name] {
			if !strings.Contains(step.Run, fragment) {
				t.Errorf("%s is missing %q", step.Name, fragment)
			}
		}
		delete(want, step.Name)
	}
	if len(want) != 0 {
		t.Fatal("outsider is missing required install, sample or released-binary checks")
	}
}
