package recipe

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/neurodesk/builder/pkg/ir"
)

func TestVariablesDependencyResolutionAndTry(t *testing.T) {
	dir := t.TempDir()
	buildYAML := `name: var-order
version: "2.5"
architectures:
  - x86_64
build:
  kind: neurodocker
  base-image: ubuntu:24.04
  pkg-manager: apt
  add-default-template: false
  add-tzdata: false
  directives:
    - variables:
        a_full: "{{ context.z_prefix }}-{{ context.version }}"
        z_prefix: "tool"
        selected:
          try:
            - condition: context.version == "1.0"
              value: "old"
            - condition: context.version == "2.5"
              value: "{{ context.a_full }}-ok"
    - environment:
        OUT: "{{ context.selected }}"
`
	if err := os.WriteFile(filepath.Join(dir, "build.yaml"), []byte(buildYAML), 0o644); err != nil {
		t.Fatalf("writing build.yaml: %v", err)
	}

	bf, err := LoadBuildFile(dir)
	if err != nil {
		t.Fatalf("LoadBuildFile() error = %v", err)
	}
	def, err := bf.Generate(nil)
	if err != nil {
		t.Fatalf("Generate() error = %v", err)
	}

	var gotOut string
	for _, d := range def.Directives {
		if env, ok := d.Directive.(ir.EnvironmentDirective); ok {
			if v, exists := env["OUT"]; exists {
				gotOut = v
			}
		}
	}
	if gotOut != "tool-2.5-ok" {
		t.Fatalf("OUT env = %q, want %q", gotOut, "tool-2.5-ok")
	}
}

func TestCopyAndRunMountNormalization(t *testing.T) {
	dir := t.TempDir()
	buildYAML := `name: files-mounts
version: "1.0"
architectures:
  - x86_64
files:
  - name: cfg.txt
    contents: "hello"
  - name: tool.sh
    url: "https://example.com/tool.sh"
    executable: true
build:
  kind: neurodocker
  base-image: ubuntu:24.04
  pkg-manager: apt
  add-default-template: false
  add-tzdata: false
  directives:
    - copy: "cfg.txt /etc/cfg.txt"
    - copy:
        - "{{ get_file('tool.sh') }}"
        - "/usr/local/bin/tool.sh"
    - run:
        - "cat {{ get_file('cfg.txt') }} && cat {{ get_file('tool.sh') }}"
        - "ls {{ get_local('models') }}"
      condition: "has_local('models')"
`
	if err := os.WriteFile(filepath.Join(dir, "build.yaml"), []byte(buildYAML), 0o644); err != nil {
		t.Fatalf("writing build.yaml: %v", err)
	}

	bf, err := LoadBuildFile(dir)
	if err != nil {
		t.Fatalf("LoadBuildFile() error = %v", err)
	}
	def, plan, err := bf.GenerateWithStagingAndLocals(nil, []string{"models"})
	if err != nil {
		t.Fatalf("GenerateWithStagingAndLocals() error = %v", err)
	}

	// Verify sorted StagingPlan contains both declared files.
	if len(plan.Files) != 2 || plan.Files[0].Name != "cfg.txt" || plan.Files[1].Name != "tool.sh" || !plan.Files[1].Executable {
		t.Fatalf("unexpected staging plan: %+v", plan.Files)
	}

	var copies [][]string
	var runMounts []ir.RunWithMountsDirective
	for _, d := range def.Directives {
		switch v := d.Directive.(type) {
		case ir.CopyDirective:
			copies = append(copies, v.Parts)
		case ir.RunWithMountsDirective:
			runMounts = append(runMounts, v)
		}
	}

	wantCopies := [][]string{
		{"cache/cfg.txt", "/etc/cfg.txt"},
		{"cache/tool.sh", "/usr/local/bin/tool.sh"},
	}
	if !reflect.DeepEqual(copies, wantCopies) {
		t.Fatalf("COPY directives = %v, want %v", copies, wantCopies)
	}

	if len(runMounts) != 1 {
		t.Fatalf("expected 1 RunWithMountsDirective, got %d", len(runMounts))
	}
	// Cache mount must be deduplicated even though get_file was called twice.
	wantMounts := []string{
		"--mount=type=bind,from=cache,source=/,target=/.neurocontainer-cache,readonly",
		"--mount=type=bind,from=models,source=/,target=/.neurocontainer-local/models,readonly",
	}
	if !reflect.DeepEqual(runMounts[0].Mounts, wantMounts) {
		t.Fatalf("RunWithMounts.Mounts = %v, want %v", runMounts[0].Mounts, wantMounts)
	}
}

func TestDirectiveConditionOptionsGroupAndDeploy(t *testing.T) {
	dir := t.TempDir()
	buildYAML := `name: cond-group
version: "1.0"
architectures:
  - x86_64
options:
  cuda:
    default: true
  unused_flag: {}
build:
  kind: neurodocker
  base-image: ubuntu:24.04
  pkg-manager: apt
  add-default-template: false
  add-tzdata: false
  directives:
    - group:
        - environment:
            GREETING: "{{ context.msg }}"
      with:
        msg: "from-group"
      condition: "context.options.cuda"
    - deploy:
        bins: ["mytool"]
        path: ["/opt/mytool/bin"]
      condition: "context.options.cuda"
    - environment:
        SKIPPED: "should-not-appear"
      condition: "context.options.unused_flag"
`
	if err := os.WriteFile(filepath.Join(dir, "build.yaml"), []byte(buildYAML), 0o644); err != nil {
		t.Fatalf("writing build.yaml: %v", err)
	}

	bf, err := LoadBuildFile(dir)
	if err != nil {
		t.Fatalf("LoadBuildFile() error = %v", err)
	}
	def, err := bf.Generate(nil)
	if err != nil {
		t.Fatalf("Generate() error = %v", err)
	}

	mergedEnv := map[string]string{}
	for _, d := range def.Directives {
		if env, ok := d.Directive.(ir.EnvironmentDirective); ok {
			for k, v := range env {
				mergedEnv[k] = v
			}
		}
	}

	if mergedEnv["GREETING"] != "from-group" {
		t.Errorf("GREETING = %q, want %q", mergedEnv["GREETING"], "from-group")
	}
	if _, exists := mergedEnv["SKIPPED"]; exists {
		t.Errorf("SKIPPED env should not be emitted when condition is false")
	}
	if mergedEnv["DEPLOY_BINS"] != "mytool" {
		t.Errorf("DEPLOY_BINS = %q, want %q", mergedEnv["DEPLOY_BINS"], "mytool")
	}
	if mergedEnv["DEPLOY_PATH"] != "/opt/mytool/bin" {
		t.Errorf("DEPLOY_PATH = %q, want %q", mergedEnv["DEPLOY_PATH"], "/opt/mytool/bin")
	}

	// Also verify trimSpacesAfterBackslash preserves continuations in rendered RUN commands.
	got := trimSpacesAfterBackslash("cmd \\\t  \n  --flag")
	if strings.Contains(got, "\\\t") || !strings.Contains(got, "\\\n  --flag") {
		t.Fatalf("trimSpacesAfterBackslash() = %q", got)
	}
}
