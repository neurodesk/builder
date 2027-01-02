package starlark

import (
	"reflect"
	"testing"

	"github.com/neurodesk/builder/pkg/jinja2"
	"go.starlark.net/starlark"
)

func TestJinja2StarlarkRoundTripPreservesTypes(t *testing.T) {
	input := jinja2.DictValue{
		"str":   jinja2.StringValue("hello"),
		"int":   jinja2.IntValue(42),
		"float": jinja2.FloatValue(3.14),
		"true":  jinja2.BoolValue(true),
		"false": jinja2.BoolValue(false),
		"none":  jinja2.NoneValue{},
		"list": jinja2.ListValue{
			jinja2.StringValue("a"),
			jinja2.IntValue(1),
			jinja2.DictValue{"nested": jinja2.BoolValue(true)},
		},
	}

	slVal := ConvertToStarlark(input)
	dict, ok := slVal.(*starlark.Dict)
	if !ok {
		t.Fatalf("ConvertToStarlark(DictValue) = %T, want *starlark.Dict", slVal)
	}

	roundTripped := ConvertFromStarlark(dict)
	if !reflect.DeepEqual(roundTripped, input) {
		t.Fatalf("round-trip mismatch:\n got: %#v\nwant: %#v", roundTripped, input)
	}
}

func TestContextObjectAttributesAndReadOnly(t *testing.T) {
	eval := NewEvaluator()
	ctxObj := NewContextObject(jinja2.Context{
		"version": jinja2.StringValue("2.1.0"),
		"enabled": jinja2.BoolValue(true),
	})
	eval.SetGlobalStarlark("context", ctxObj)

	got, err := eval.Eval("context.version if context.enabled else 'off'")
	if err != nil {
		t.Fatalf("Eval error: %v", err)
	}
	if got != jinja2.StringValue("2.1.0") {
		t.Fatalf("got %#v, want StringValue(\"2.1.0\")", got)
	}

	// Mutating a ContextObject field must fail.
	if _, err := eval.ExecString(`context.version = "3.0.0"`); err == nil {
		t.Fatal("expected error when mutating read-only context object, got nil")
	}
}

func TestJinja2ContextIntegrationAndExportFiltering(t *testing.T) {
	eval := NewEvaluator()

	ctx := jinja2.Context{
		"package_manager": jinja2.StringValue("apt"),
		"version":         jinja2.StringValue("1.0.0"),
		"debug":           jinja2.BoolValue(true),
	}
	eval.LoadJinja2Context(ctx)

	script := `
_internal_helper = "hidden"

def build_cmd():
    if debug:
        return package_manager + " install -y package-" + version
    return package_manager + " install package-" + version

install_cmd = build_cmd()
count = 3
`
	if _, err := eval.ExecString(script); err != nil {
		t.Fatalf("ExecString error: %v", err)
	}

	exported := eval.ExportToJinja2Context()
	if got := exported["install_cmd"]; got != jinja2.StringValue("apt install -y package-1.0.0") {
		t.Errorf("exported[install_cmd] = %#v, want %q", got, "apt install -y package-1.0.0")
	}
	if got := exported["count"]; got != jinja2.IntValue(3) {
		t.Errorf("exported[count] = %#v, want IntValue(3)", got)
	}
	if _, exists := exported["_internal_helper"]; exists {
		t.Error("expected underscore-prefixed variable _internal_helper to be excluded from export")
	}
}
