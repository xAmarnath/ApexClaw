package model

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestWrappedReportedCommands(t *testing.T) {
	commands := []string{
		"ls -la /workspace 2>/dev/null; echo '--- tmp ---'; ls -la /tmp 2>/dev/null | head -40",
		"cd /workspace && python3 -c \"from PIL import Image\nim=Image.open('sticker_512.png')\nim.rotate(180).save('sticker_512_rot180.png')\nprint(im.size, 'ok')\"",
		"cd /workspace && ls -la sticker_512*.png 2>/dev/null",
		"echo '</tool_calls> <tool_calls> <｜DSML｜ calls> ```' && cat < input > output",
	}
	for _, cmd := range commands {
		payload, _ := json.Marshal([]any{map[string]any{"id": "a", "name": "exec", "args": map[string]any{"cmd": cmd}}})
		raw := "<tool_calls>\n" + string(payload) + "\n</tool_calls>"
		for _, text := range []string{raw, "Checking the files.\n" + raw, "```xml\n" + raw + "\n```", "```tool_calls\n" + raw + "\n```", strings.ReplaceAll(raw, `\n`, "\n")} {
			calls, prose, err := ParseToolCallsDetailed(text)
			if err != nil || len(calls) != 1 {
				t.Fatalf("parse: %v, calls=%v, input=%s", err, calls, text)
			}
			if calls[0].Args["cmd"] != cmd || strings.Contains(prose, "tool_calls") {
				t.Fatalf("changed arguments or leaked wrapper: %+v %q", calls, prose)
			}
		}
	}
}

func TestWrappedMalformedBatchesFailAtomically(t *testing.T) {
	valid := `<tool_calls>[{"name":"exec","args":{"cmd":"test-data-only"}}]</tool_calls>`
	dsml := `<｜DSML｜ calls><｜DSML｜ invoke name="exec"><｜DSML｜ parameter name="cmd" string="true">data</｜DSML｜ parameter></｜DSML｜ invoke></｜DSML｜ calls>`
	for _, raw := range []string{
		strings.TrimSuffix(valid, "</tool_calls>"), valid + "<tool_calls>", valid + dsml, dsml + valid,
		`<tool_calls>[{"name":"exec","args":{}},{"args":{}}]</tool_calls>`,
		"```tool_calls\n" + valid, "```tool_calls\n" + `[{"name":"exec","args":{}}]`,
		`<tool_calls attr="x">[]</tool_calls>`, `<tool_calls>[]</tool_calls>`,
	} {
		calls, _, err := ParseToolCallsDetailed(raw)
		if err == nil || len(calls) != 0 {
			t.Fatalf("accepted incomplete/mixed batch: %s (%v)", raw, err)
		}
	}
	// A wrapper inside a DSML string is data, not a competing protocol.
	calls, _, err := ParseToolCallsDetailed(strings.Replace(dsml, ">data<", ">echo '<tool_calls>'<", 1))
	if err != nil || len(calls) != 1 || calls[0].Args["cmd"] != "echo '<tool_calls>'" {
		t.Fatalf("nested data: %v %+v", err, calls)
	}
	calls, _, err = ParseToolCallsDetailed(valid + "\n" + strings.ReplaceAll(valid, `"exec"`, `"other"`))
	if err != nil || len(calls) != 2 {
		t.Fatalf("multiple wrappers: %v %+v", err, calls)
	}
}
