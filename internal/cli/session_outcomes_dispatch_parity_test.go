// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package cli

import (
	"flag"
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"testing"
)

func TestSessionOutcomeDispatchFlagsMatchInvestigateNamesAndArity(t *testing.T) {
	want := sessionOutcomeInvestigateFlagArity(t)
	registered := flag.NewFlagSet("investigate-parity", flag.ContinueOnError)
	var database databaseFlags
	database.register(registered)
	for name, boolean := range sessionOutcomeFlagArity(registered) {
		if _, duplicate := want[name]; duplicate {
			t.Fatalf("duplicate investigate registration for --%s", name)
		}
		want[name] = boolean
	}
	// These selectors are handled before the shared investigate flag registry.
	for name, boolean := range map[string]bool{
		"session-outcomes":    false,
		"agentgateway-db":     true,
		"agentgateway-sqlite": false,
		"agentgateway-spend":  false,
	} {
		if _, duplicate := want[name]; duplicate {
			t.Fatalf("--%s moved into the shared registry; remove its parity exception", name)
		}
		want[name] = boolean
	}
	got := sessionOutcomeFlagArity(sessionOutcomeDispatchFlags())
	for name, boolean := range want {
		actual, exists := got[name]
		if !exists {
			t.Errorf("dispatch is missing investigate option --%s", name)
		} else if actual != boolean {
			t.Errorf("dispatch arity for --%s: boolean=%t, investigate boolean=%t", name, actual, boolean)
		}
	}
	for name := range got {
		if _, exists := want[name]; !exists {
			t.Errorf("dispatch has unregistered investigate option --%s", name)
		}
	}
}

func sessionOutcomeFlagArity(flags *flag.FlagSet) map[string]bool {
	arities := make(map[string]bool)
	flags.VisitAll(func(option *flag.Flag) {
		boolean, ok := option.Value.(interface{ IsBoolFlag() bool })
		arities[option.Name] = ok && boolean.IsBoolFlag()
	})
	return arities
}

func sessionOutcomeInvestigateFlagArity(t *testing.T) map[string]bool {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "run.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var body *ast.BlockStmt
	for _, declaration := range file.Decls {
		if function, ok := declaration.(*ast.FuncDecl); ok && function.Name.Name == "runWithExporter" {
			body = function.Body
			break
		}
	}
	if body == nil {
		t.Fatal("cannot find the shared investigate flag registry in runWithExporter")
	}
	arities := make(map[string]bool)
	ast.Inspect(body, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		receiver, ok := selector.X.(*ast.Ident)
		if !ok || receiver.Name != "flags" {
			return true
		}
		nameIndex, boolean := 0, false
		switch selector.Sel.Name {
		case "SetOutput", "Parse", "Visit", "NArg":
			return true
		case "Bool", "BoolFunc":
			boolean = true
		case "BoolVar":
			nameIndex, boolean = 1, true
		case "String", "Int", "Int64", "Uint", "Uint64", "Float64", "Duration", "Func":
		case "StringVar", "IntVar", "Int64Var", "UintVar", "Uint64Var", "Float64Var", "DurationVar", "TextVar":
			nameIndex = 1
		default:
			t.Fatalf("unhandled flags.%s in investigate; extend the parity test rather than skipping registration", selector.Sel.Name)
		}
		if len(call.Args) <= nameIndex {
			t.Fatal("investigate flag registration has no name")
		}
		literal, ok := call.Args[nameIndex].(*ast.BasicLit)
		if !ok || literal.Kind != token.STRING {
			t.Fatal("investigate flag names are no longer literals; update the parity test")
		}
		name, err := strconv.Unquote(literal.Value)
		if err != nil {
			t.Fatal(err)
		}
		if _, duplicate := arities[name]; duplicate {
			t.Fatalf("duplicate investigate registration for --%s", name)
		}
		arities[name] = boolean
		return true
	})
	if len(arities) == 0 {
		t.Fatal("no shared investigate flag registrations found")
	}
	return arities
}

func TestSessionOutcomeDispatchGatewaySelectorArity(t *testing.T) {
	flags := sessionOutcomeDispatchFlags()
	for _, name := range []string{"agentgateway-db", "agentgateway-sqlite", "agentgateway-spend"} {
		t.Run(name, func(t *testing.T) {
			option := flags.Lookup(name)
			if option == nil {
				t.Fatal("gateway selector missing from dispatch")
			}
			boolean, ok := option.Value.(interface{ IsBoolFlag() bool })
			isBool := ok && boolean.IsBoolFlag()
			_, _, err := gatewayArguments([]string{"investigate", "--" + name})
			if (err == nil) != isBool {
				t.Fatal("dispatch selector arity differs from the actual gateway adapter", err)
			}
			if !isBool {
				if _, _, err := gatewayArguments([]string{"investigate", "--" + name, "parity.csv"}); err != nil {
					t.Fatal("value-taking gateway selector rejected its argument", err)
				}
			}
		})
	}
}
