package recipe

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/neurodesk/builder/pkg/common"
	"github.com/neurodesk/builder/pkg/ir"
	"github.com/neurodesk/builder/pkg/jinja2"
)

func TestStarlarkDirectiveValidation(t *testing.T) {
	ctx := Context{}

	tests := []struct {
		name      string
		directive StarlarkDirective
		wantErr   bool
	}{
		{
			name:      "empty directive",
			directive: StarlarkDirective{},
			wantErr:   true,
		},
		{
			name: "valid script",
			directive: StarlarkDirective{
				Script: jinja2.TemplateString("x = 1 + 1"),
			},
			wantErr: false,
		},
		{
			name: "valid file",
			directive: StarlarkDirective{
				File: "script.star",
			},
			wantErr: false,
		},
		{
			name: "both script and file",
			directive: StarlarkDirective{
				Script: jinja2.TemplateString("x = 1"),
				File:   "script.star",
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.directive.Validate(ctx)
			if (err != nil) != tt.wantErr {
				t.Errorf("StarlarkDirective.Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestStarlarkDirectiveEmitsIRAndVariables(t *testing.T) {
	ctx := newContext(
		common.PkgManagerApt,
		"1.2.3",
		nil,
		ir.New(),
		nil,
	)
	ctx.SetVariable("app_name", "myapp")
	ctx.SetVariable("enable_ssl", true)

	directive := StarlarkDirective{
		Script: jinja2.TemplateString(`
def main():
    # context and local must expose identical recipe values
    if context.version != local.version or context.app_name != local.app_name:
        fail("context/local mismatch")

    install_packages("curl", "wget")
    set_environment("APP_NAME", context.app_name)
    set_environment("APP_VERSION", context.version)

    if context.enable_ssl:
        run_command("echo ssl-enabled")
    run_command("echo done")

    set_variable("full_name", context.app_name + "-" + context.version)
    set_variable("retries", 3)
    set_variable("enabled", context.enable_ssl)
    set_variable("tags", ["a", "b"])
    set_variable("meta", {"k": "v"})

main()
`),
	}

	if err := directive.Apply(ctx, "starlark-1"); err != nil {
		t.Fatalf("StarlarkDirective.Apply() error = %v", err)
	}

	// Verify typed variable propagation and cleanup of internal _starlark_env_ keys.
	wantVars := map[string]jinja2.Value{
		"full_name": jinja2.StringValue("myapp-1.2.3"),
		"retries":   jinja2.IntValue(3),
		"enabled":   jinja2.BoolValue(true),
		"tags":      jinja2.ListValue{jinja2.StringValue("a"), jinja2.StringValue("b")},
		"meta":      jinja2.DictValue{"k": jinja2.StringValue("v")},
	}
	for k, want := range wantVars {
		got, ok := ctx.variables[k]
		if !ok {
			t.Errorf("missing variable %q", k)
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("variable %q = %#v, want %#v", k, got, want)
		}
	}
	for k := range ctx.variables {
		if strings.HasPrefix(k, "_starlark_env_") {
			t.Errorf("temporary variable %q was not cleaned up", k)
		}
	}

	// Verify a second directive does not replay run_command entries from the first.
	second := StarlarkDirective{
		Script: jinja2.TemplateString(`run_command("echo second")`),
	}
	if err := second.Apply(ctx, "starlark-2"); err != nil {
		t.Fatalf("second StarlarkDirective.Apply() error = %v", err)
	}

	def, err := ctx.Compile()
	if err != nil {
		t.Fatalf("Compile() error = %v", err)
	}

	var runCmds []string
	var envMap map[string]string
	for _, d := range def.Directives {
		switch v := d.Directive.(type) {
		case ir.RunDirective:
			runCmds = append(runCmds, string(v))
		case ir.EnvironmentDirective:
			envMap = map[string]string(v)
		}
	}

	// Expected RUN directives: install_packages, "echo ssl-enabled", "echo done", "echo second".
	if len(runCmds) != 4 {
		t.Fatalf("got %d RUN directives (%v), want 4", len(runCmds), runCmds)
	}
	if !strings.Contains(runCmds[0], "apt-get install") || !strings.Contains(runCmds[0], "curl") || !strings.Contains(runCmds[0], "wget") {
		t.Errorf("unexpected install_packages RUN command: %q", runCmds[0])
	}
	if runCmds[1] != "echo ssl-enabled" || runCmds[2] != "echo done" || runCmds[3] != "echo second" {
		t.Errorf("unexpected run_command sequence: %v", runCmds[1:])
	}

	wantEnv := map[string]string{"APP_NAME": "myapp", "APP_VERSION": "1.2.3"}
	if !reflect.DeepEqual(envMap, wantEnv) {
		t.Errorf("EnvironmentDirective = %v, want %v", envMap, wantEnv)
	}
}

func TestStarlarkDirectiveFileLoading(t *testing.T) {
	incDir := t.TempDir()
	scriptPath := filepath.Join(incDir, "setup.star")
	if err := os.WriteFile(scriptPath, []byte(`set_variable("loaded_from_file", context.version)`), 0o644); err != nil {
		t.Fatalf("writing script file: %v", err)
	}

	ctx := newContext(common.PkgManagerApt, "9.0.0", []string{incDir}, ir.New(), nil)
	if err := (StarlarkDirective{File: "setup.star"}).Apply(ctx, "src"); err != nil {
		t.Fatalf("Apply(file) error = %v", err)
	}
	if got := ctx.variables["loaded_from_file"]; got != jinja2.StringValue("9.0.0") {
		t.Fatalf("loaded_from_file = %#v, want StringValue(\"9.0.0\")", got)
	}

	if err := (StarlarkDirective{File: "missing.star"}).Apply(ctx, "src"); err == nil {
		t.Fatal("expected error for missing starlark file, got nil")
	}
}
