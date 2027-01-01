package ir

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestGenerateDockerfileLiteralFileAndDirectives(t *testing.T) {
	b := New().
		AddFromImage("s1", "ubuntu:24.04").
		SetWorkingDirectory("s2", "/work").
		AddCopy("s3", "a.txt", "b.txt", "/work/").
		AddLiteralFile("s4", "/opt/bin/run.sh", "#!/bin/sh\necho hi", true).
		AddLiteralFile("s5", "/top.txt", "plain\n", false).
		SetExecEntryPoint("s6", []string{"/opt/bin/run.sh"})

	def, err := b.Compile()
	if err != nil {
		t.Fatalf("Compile() error = %v", err)
	}

	df, err := GenerateDockerfile(def)
	if err != nil {
		t.Fatalf("GenerateDockerfile() error = %v", err)
	}

	if !strings.Contains(df, `COPY "a.txt" "b.txt" "/work/"`) {
		t.Fatalf("expected multi-source COPY in Dockerfile:\n%s", df)
	}
	if !strings.Contains(df, "WORKDIR /work") {
		t.Fatalf("expected WORKDIR /work in Dockerfile:\n%s", df)
	}

	// Extract the two RUN commands emitted for LiteralFileDirective.
	var runCmds []string
	for _, line := range strings.Split(df, "\n") {
		if !strings.HasPrefix(line, "RUN ") {
			continue
		}
		var argv []string
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "RUN ")), &argv); err != nil {
			t.Fatalf("decoding RUN line %q: %v", line, err)
		}
		runCmds = append(runCmds, argv[2])
	}
	if len(runCmds) != 2 {
		t.Fatalf("expected 2 RUN commands for literal files, got %d:\n%s", len(runCmds), df)
	}

	// Executable nested file: creates parent dir, adds missing trailing newline, runs chmod +x.
	if !strings.Contains(runCmds[0], "mkdir -p /opt/bin\n") {
		t.Errorf("expected mkdir -p /opt/bin in first literal file command, got:\n%s", runCmds[0])
	}
	if !strings.Contains(runCmds[0], "echo hi\nEOF\n") {
		t.Errorf("expected trailing newline before EOF, got:\n%s", runCmds[0])
	}
	if !strings.Contains(runCmds[0], `chmod +x "$TARGET"`) {
		t.Errorf("expected chmod +x for executable file, got:\n%s", runCmds[0])
	}

	// Non-executable root-level file: skips mkdir -p "/", no chmod +x.
	if strings.Contains(runCmds[1], "mkdir -p") {
		t.Errorf("did not expect mkdir -p for root-level file, got:\n%s", runCmds[1])
	}
	if strings.Contains(runCmds[1], "chmod +x") {
		t.Errorf("did not expect chmod +x for non-executable file, got:\n%s", runCmds[1])
	}
}

func TestGenerateDockerfileRejectsInvalidCopy(t *testing.T) {
	def, err := New().AddFromImage("s1", "ubuntu:24.04").AddCopy("s2", "only-one-part").Compile()
	if err != nil {
		t.Fatalf("Compile() error = %v", err)
	}
	if _, err := GenerateDockerfile(def); err == nil {
		t.Fatal("expected error for COPY with fewer than 2 parts, got nil")
	}
}
