package tools

import "testing"

func TestValidateArgs(t *testing.T) {
	tool := &ToolDef{Name: "test", Args: []ToolArg{{Name: "path", Type: ArgString, Required: true}, {Name: "count", Type: ArgInt}, {Name: "flag", Type: ArgBool}, {Name: "mode", Type: ArgString, Enum: []string{"a", "b"}}}}
	for _, args := range []map[string]any{{}, {"path": 3.0}, {"path": "x", "count": 1.5}, {"path": "x", "flag": "maybe"}, {"path": "x", "mode": "c"}, {"path": "x", "count": "NaN"}} {
		if ValidateArgs(tool, args) == nil {
			t.Fatalf("invalid args accepted: %v", args)
		}
	}
	args := map[string]any{"path": "", "count": "3", "flag": "false", "mode": "a"}
	if err := ValidateArgs(tool, args); err != nil {
		t.Fatal(err)
	}
	if args["count"] != float64(3) || args["flag"] != false {
		t.Fatal(args)
	}
}
