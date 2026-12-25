package main

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestTheBackgroundJobsSwitchAcceptsOnlyOnOrOff(t *testing.T) {
	for value, want := range map[string]bool{"": true, "on": true, " on ": true, "off": false, " off\n": false} {
		got, err := backgroundJobsEnabled(value)
		if err != nil || got != want {
			t.Errorf("%q = %v %v, want %v", value, got, err, want)
		}
	}
	for _, value := range []string{"OFF", "false", "0", "no", "disabled", "of"} {
		if _, err := backgroundJobsEnabled(value); err == nil {
			t.Errorf("%q was accepted", value)
		}
	}
}

func TestBackgroundJobsRunOnlyWhenTheSwitchIsOn(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		var started atomic.Int32
		jobs := []backgroundJob{
			{name: "first", run: func(context.Context) { started.Add(1) }},
			{name: "second", run: func(context.Context) { started.Add(1) }},
		}
		var group sync.WaitGroup
		startBackgroundJobs(context.Background(), &group, enabled, jobs)
		group.Wait()
		want := int32(0)
		if enabled {
			want = 2
		}
		if got := started.Load(); got != want {
			t.Fatalf("enabled=%v started %d jobs, want %d", enabled, got, want)
		}
	}
}

func TestEveryBackgroundJobInMainGoesThroughTheSwitch(t *testing.T) {
	files := token.NewFileSet()
	parsed, err := parser.ParseFile(files, "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var mainBody *ast.BlockStmt
	for _, declaration := range parsed.Decls {
		if function, ok := declaration.(*ast.FuncDecl); ok && function.Name.Name == "main" {
			mainBody = function.Body
		}
	}
	if mainBody == nil {
		t.Fatal("main.go has no main function")
	}
	var goStatements, unguardedPasses int
	var guarded []ast.Node
	ast.Inspect(mainBody, func(node ast.Node) bool {
		switch statement := node.(type) {
		case *ast.GoStmt:
			goStatements++
		case *ast.IfStmt:
			if identifier, ok := statement.Cond.(*ast.Ident); ok && identifier.Name == "backgroundJobsOn" {
				guarded = append(guarded, statement.Body)
			}
		case *ast.CallExpr:
			if identifier, ok := statement.Fun.(*ast.Ident); ok && identifier.Name == "maintenancePass" {
				inside := false
				for _, body := range guarded {
					if statement.Pos() >= body.Pos() && statement.End() <= body.End() {
						inside = true
					}
				}
				if !inside {
					unguardedPasses++
				}
			}
		}
		return true
	})
	if goStatements != 1 {
		t.Fatalf("main starts %d goroutines of its own, want only the shutdown watcher; start jobs through startBackgroundJobs", goStatements)
	}
	if unguardedPasses != 0 {
		t.Fatal("main runs a maintenance pass that the switch does not guard")
	}
	source := readMainSource(t)
	if !strings.Contains(source, `backgroundJobsEnabled(os.Getenv("SESAME_BACKGROUND_JOBS"))`) || !strings.Contains(source, "startBackgroundJobs(ctx, &backgroundJobs, backgroundJobsOn, jobs)") {
		t.Fatal("main does not read the switch or does not start its jobs through it")
	}
}

func TestAServerWithoutBackgroundJobsSaysItLiftsNothing(t *testing.T) {
	if !regexp.MustCompile(`LiftsEndedRestrictions:\s+backgroundJobsOn,`).MatchString(readMainSource(t)) {
		t.Fatal("main does not tell the API whether ended restrictions are lifted")
	}
}

func readMainSource(t *testing.T) string {
	t.Helper()
	source, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	return string(source)
}
