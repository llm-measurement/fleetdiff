// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package cli

import (
	"bytes"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestNetworkGuardSQLiteProcess(t *testing.T) {
	const source = `package postgres
import ("context"; process "os/exec")
func exportSQLite() {
	binary, _ := process.LookPath("sqlite3")
	cmd := process.CommandContext(context.Background(), binary, "-safe", "-readonly")
	runSQLiteCommand(cmd)
}
func runSQLiteCommand(cmd *process.Cmd) {
	_, _ = cmd.StdoutPipe()
	_ = cmd.Start()
	_ = cmd.Wait()
}
`
	root := t.TempDir()
	writeNetworkFixture(t, root, "go.mod", "module github.com/llm-measurement/fleetdiff\n\ngo 1.26.0\n")
	writeNetworkFixture(t, root, "cmd/tool/main.go", "package main\nimport (_ \"net\"; _ \"syscall\")\nfunc main() {}\n")
	writeNetworkFixture(t, root, "internal/postgres/sqlite.go", source)
	packages := listNetworkPackages(t, root)
	if got := networkFindings(t, packages); len(got) != 0 {
		t.Fatalf("reviewed SQLite process rejected: %v", got)
	}
	dependencies := slices.DeleteFunc(slices.Clone(packages), func(p networkPackage) bool { return !p.Standard })
	edit := func(old, replacement string) string { return strings.Replace(source, old, replacement, 1) }
	dot := strings.ReplaceAll(edit(`process "os/exec"`, `. "os/exec"`), "process.", "")
	for _, tc := range []struct {
		name, owner, file, source, want string
	}{
		{"reviewed_alias", databaseAdapter, "sqlite.go", source, ""},
		{"reviewed_dot", databaseAdapter, "sqlite.go", dot, ""},
		{"offline_cli", "github.com/llm-measurement/fleetdiff/internal/cli", "sqlite.go", source, "forbidden import os/exec"},
		{"offline_spend", "github.com/llm-measurement/fleetdiff/internal/spend", "sqlite.go", source, "forbidden import os/exec"},
		{"main", databaseMain, "sqlite.go", source, "forbidden import os/exec"},
		{"transitive", "example.com/transitive", "sqlite.go", source, "forbidden import os/exec"},
		{"wrong_file", databaseAdapter, "other.go", source, "forbidden import os/exec"},
		{"nested_file", databaseAdapter, "nested/sqlite.go", source, "forbidden import os/exec"},
		{"wrong_function", databaseAdapter, "sqlite.go", edit("func exportSQLite()", "func other()"), "os/exec.CommandContext"},
		{"method", databaseAdapter, "sqlite.go", edit("func exportSQLite()", "type reader struct{}; func (reader) exportSQLite()"), "os/exec.CommandContext"},
		{"closure", databaseAdapter, "sqlite.go", edit("_ = cmd.Start()", "func() { _ = cmd.Start() }()"), "os/exec.Start"},
		{"saved_constructor", databaseAdapter, "sqlite.go", source + "var saved = process.CommandContext\n", "os/exec.CommandContext"},
		{"saved_start", databaseAdapter, "sqlite.go", edit("_ = cmd.Start()", "saved := cmd.Start; _ = saved()"), "os/exec.Start"},
		{"method_expression", databaseAdapter, "sqlite.go", edit("cmd.Start()", "(*process.Cmd).Start(cmd)"), "os/exec.Start"},
		{"generic_command", databaseAdapter, "sqlite.go", edit("process.CommandContext(context.Background(), binary,", "process.Command(binary,") + "var _ = context.Background\n", "os/exec.Command"},
		{"generic_lookup", databaseAdapter, "sqlite.go", edit(`LookPath("sqlite3")`, `LookPath("sh")`), "os/exec.LookPath"},
		{"run", databaseAdapter, "sqlite.go", edit("cmd.Start()", "cmd.Run()"), "os/exec.Run"},
		{"output", databaseAdapter, "sqlite.go", edit("_ = cmd.Start()", "_, _ = cmd.Output()"), "os/exec.Output"},
		{"wrong_helper", databaseAdapter, "sqlite.go", strings.ReplaceAll(source, "runSQLiteCommand", "other"), "os/exec.Start"},
		{"start_in_export", databaseAdapter, "sqlite.go", edit("runSQLiteCommand(cmd)", "_ = cmd.Start(); runSQLiteCommand(cmd)"), "os/exec.Start"},
		{"start_process", databaseAdapter, "sqlite.go", edit(`"context"`, `"context"; "os"`) + "var _ = os.StartProcess\n", "os.StartProcess"},
		{"raw_process", databaseAdapter, "sqlite.go", edit(`"context"`, `"context"; "syscall"`) + "var _ = syscall.Exec\n", "syscall.Exec"},
		{"raw_socket", databaseAdapter, "sqlite.go", edit(`"context"`, `"context"; "syscall"`) + "var _ = syscall.Socket\n", "syscall.Socket"},
		{"network", databaseAdapter, "sqlite.go", edit(`"context"`, `"context"; "net"`) + "var _ = net.Listen\n", "net.Listen"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeNetworkFixture(t, dir, tc.file, tc.source)
			file, err := parser.ParseFile(token.NewFileSet(), tc.file, tc.source, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			p := networkPackage{ImportPath: tc.owner, Dir: dir, GoFiles: []string{tc.file}}
			for _, spec := range file.Imports {
				path, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					t.Fatal(err)
				}
				p.Imports = append(p.Imports, path)
			}
			got := networkFindings(t, append(slices.Clone(dependencies), p))
			if tc.want == "" && len(got) != 0 || tc.want != "" && !strings.Contains(strings.Join(got, "\n"), tc.want) {
				t.Fatalf("want %q; findings: %v", tc.want, got)
			}
		})
	}
	// The permitted adapter must not mask process imports from another owner,
	// including standard-library dependencies whose bodies are not scanned.
	for _, standard := range []bool{false, true} {
		extra := networkPackage{ImportPath: "example.com/indirect", Standard: standard, Imports: []string{"os/exec"}}
		got := networkFindings(t, append(slices.Clone(packages), extra))
		if !slices.Contains(got, "os/exec: forbidden dependency in production graph") {
			t.Fatalf("missed indirect process dependency (standard=%t): %v", standard, got)
		}
	}
	writeNetworkFixture(t, root, "internal/postgres/sqlite.go", edit(`"context"`, `"context"; _ "net/http"`))
	got := networkFindings(t, listNetworkPackages(t, root))
	if !strings.Contains(strings.Join(got, "\n"), "forbidden import net/http") || !slices.Contains(got, "net/http: forbidden dependency in production graph") {
		t.Fatalf("SQLite exception masked HTTP: %v", got)
	}
}

func TestNetworkGuardSQLiteLibraryCallersStayOffline(t *testing.T) {
	for _, args := range [][]string{
		{"export", "agentgateway", "--agentgateway-sqlite", "PRIVATE_DB", "--out", "new"},
		{"investigate", "--agentgateway-sqlite", "PRIVATE_DB"},
		{"what-if", "--agentgateway-sqlite", "PRIVATE_DB", "--from", "claude-sonnet-5-5", "--to", "gpt-6.1-sol", "--fraction", "0.5"},
	} {
		for _, embedded := range []bool{false, true} {
			var out, errs bytes.Buffer
			var code int
			if embedded {
				code = RunWithInput(args, strings.NewReader(""), &out, &errs)
			} else {
				code = Run(args, &out, &errs)
			}
			if code != 1 || out.Len() != 0 || !strings.Contains(errs.String(), "offline caller") {
				t.Fatalf("SQLite capability reached library caller (embedded=%t): exit=%d out=%q errors=%q", embedded, code, &out, &errs)
			}
		}
	}
}
