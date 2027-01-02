package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeExecutableScript(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
		t.Fatalf("write script %s: %v", p, err)
	}
	return p
}

func TestRunReadsDEPLOY_PATH(t *testing.T) {
	dir := t.TempDir()
	writeExecutableScript(t, dir, "ok-tool", "#!/bin/sh\necho ok\n")

	t.Setenv("DEPLOY_BINS", "")
	t.Setenv("DEPLOY_PATH", dir)
	t.Setenv("DEPLOY_PATHS", "")

	var out bytes.Buffer
	tester := &containerTester{}
	if err := tester.run(nil, &out); err != nil {
		t.Fatalf("expected success for valid DEPLOY_PATH executable, got error: %v\noutput: %s", err, out.String())
	}

	var res TestResults
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("decode json: %v", err)
	}
	if len(res.DeployPaths) != 1 || res.DeployPaths[0] != dir {
		t.Fatalf("DeployPaths = %v, want [%s]", res.DeployPaths, dir)
	}
	if _, ok := res.Executables["ok-tool"]; !ok {
		t.Fatalf("expected ok-tool in results, got %v", res.Executables)
	}
}

func TestRunFallsBackToDEPLOY_PATHS(t *testing.T) {
	dir := t.TempDir()
	writeExecutableScript(t, dir, "fallback-tool", "#!/bin/sh\necho ok\n")

	t.Setenv("DEPLOY_BINS", "")
	t.Setenv("DEPLOY_PATH", "")
	t.Setenv("DEPLOY_PATHS", dir)

	var out bytes.Buffer
	tester := &containerTester{}
	if err := tester.run(nil, &out); err != nil {
		t.Fatalf("expected success for DEPLOY_PATHS fallback, got error: %v", err)
	}

	var res TestResults
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("decode json: %v", err)
	}
	if _, ok := res.Executables["fallback-tool"]; !ok {
		t.Fatalf("expected fallback-tool in results, got %v", res.Executables)
	}
}

func TestRunReturnsErrorOnMissingDeployBin(t *testing.T) {
	t.Setenv("DEPLOY_BINS", "definitely-missing-neurodesk-bin-xyz")
	t.Setenv("DEPLOY_PATH", "")
	t.Setenv("DEPLOY_PATHS", "")

	var out bytes.Buffer
	tester := &containerTester{}
	err := tester.run(nil, &out)
	if err == nil {
		t.Fatalf("expected non-nil error for missing executable, got nil; output=%s", out.String())
	}
	if !strings.Contains(err.Error(), "definitely-missing-neurodesk-bin-xyz") {
		t.Fatalf("expected failing binary name in error, got: %v", err)
	}

	var res TestResults
	if jerr := json.Unmarshal(out.Bytes(), &res); jerr != nil {
		t.Fatalf("expected valid JSON output even on failure: %v", jerr)
	}
	if res.Executables["definitely-missing-neurodesk-bin-xyz"].Error == "" {
		t.Fatalf("expected recorded error in JSON result")
	}
}

func TestRunReturnsErrorOnBrokenScriptDependency(t *testing.T) {
	dir := t.TempDir()
	writeExecutableScript(t, dir, "broken-script", "#!/nonexistent/interpreter-xyz\necho hi\n")

	t.Setenv("DEPLOY_BINS", "")
	t.Setenv("DEPLOY_PATH", dir)
	t.Setenv("DEPLOY_PATHS", "")

	var out bytes.Buffer
	tester := &containerTester{}
	err := tester.run(nil, &out)
	if err == nil {
		t.Fatalf("expected non-nil error for script with missing interpreter, got nil; output=%s", out.String())
	}
	if !strings.Contains(err.Error(), "broken-script") {
		t.Fatalf("expected broken-script in error, got: %v", err)
	}
}
