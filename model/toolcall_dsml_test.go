package model

import (
	"encoding/json"
	"strings"
	"testing"
)

const reportedDSML = `<｜DSML｜ calls>
<｜DSML｜ invoke name="exec">
<｜DSML｜ parameter name="cmd" string="true">cd /tmp && unzip -q -o jadx.zip -d jadx && chmod +x jadx/bin/* && ls jadx/bin && jadx/bin/jadx --version 2>&1 | head -2</｜DSML｜ parameter>
<｜DSML｜ parameter name="timeout" string="false">300</｜DSML｜ parameter>
</｜DSML｜ invoke>
</｜DSML｜ calls>`

func TestDSMLReportedVariants(t *testing.T) {
	for _, bars := range []string{"｜", "｜｜", "|", "||"} {
		for _, fence := range []string{"", "dsml", "xml", "tool_calls"} {
			t.Run(bars+fence, func(t *testing.T) {
				text := strings.ReplaceAll(reportedDSML, "｜", bars)
				if fence != "" {
					text = "```" + fence + "\n" + text + "\n```"
				}
				calls, prose, err := ParseToolCallsDetailed("Checking the file.\n" + text)
				if err != nil || len(calls) != 1 {
					t.Fatalf("%v: %+v", err, calls)
				}
				if calls[0].Name != "exec" || calls[0].Args["timeout"] != float64(300) || prose != "Checking the file." {
					t.Fatalf("%+v / %q", calls, prose)
				}
				want := "cd /tmp && unzip -q -o jadx.zip -d jadx && chmod +x jadx/bin/* && ls jadx/bin && jadx/bin/jadx --version 2>&1 | head -2"
				if calls[0].Args["cmd"] != want {
					t.Fatalf("shell text altered: %q", calls[0].Args["cmd"])
				}
			})
		}
	}
}

func TestDSMLMultipleCallsAndTypedValues(t *testing.T) {
	input := `<｜｜DSML｜｜ calls>
<｜｜DSML｜｜ invoke name="exec_chain">
<｜｜DSML｜｜ parameter name="commands" string="false">["ls -la Telegram-Beta.apk", "sha256sum Telegram-Beta.apk", "ls -la /tmp/rustdex/bin/linux-x86_64/rustdex 2>/dev/null || echo NO_RUSTDEX", "ls /tmp/simbind/ 2>/dev/null | head"]</｜｜DSML｜｜ parameter>
<｜｜DSML｜｜ parameter name="stop_on_error" string="false">false</｜｜DSML｜｜ parameter>
</｜｜DSML｜｜ invoke>
<｜｜DSML｜｜ invoke name="exec">
<｜｜DSML｜｜ parameter name="cmd" string="true">printf '%s\n' '&amp; &lt; "quoted"'; cat < input > output
echo done</｜｜DSML｜｜ parameter>
</｜｜DSML｜｜ invoke>
</｜｜DSML｜｜ calls>`
	calls, _, err := ParseToolCallsDetailed(input)
	if err != nil || len(calls) != 2 {
		t.Fatalf("%v: %+v", err, calls)
	}
	if len(calls[0].Args["commands"].([]any)) != 4 || calls[0].Args["stop_on_error"] != false || calls[0].ID == calls[1].ID {
		t.Fatal(calls)
	}
	if calls[1].Args["cmd"] != "printf '%s\\n' '&amp; &lt; \"quoted\"'; cat < input > output\necho done" {
		t.Fatal(calls[1].Args)
	}
	for _, value := range []string{`{"key":[1,true]}`, `null`, `42`, `"text"`} {
		text := strings.Replace(reportedDSML, ">300<", ">"+value+"<", 1)
		if _, _, err := ParseToolCallsDetailed(text); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDSMLRejectsEntireMalformedBatch(t *testing.T) {
	for _, input := range []string{
		strings.TrimSuffix(reportedDSML, "</｜DSML｜ calls>"),
		reportedDSML + "\n<｜DSML｜ invoke",
		strings.Replace(reportedDSML, ">300<", ">invalid<", 1),
		strings.Replace(reportedDSML, `name="timeout"`, `name="cmd"`, 1),
		strings.Replace(reportedDSML, `string="false"`, `string="maybe"`, 1),
		strings.Replace(reportedDSML, `name="exec"`, `name="exec" name="other"`, 1),
		strings.Replace(reportedDSML, "</｜DSML｜ parameter>", "", 1),
		"<｜DSML｜ calls></｜DSML｜ calls>",
		"<｜DSML", "</｜｜DSML｜｜ invoke>",
		"```xml\n" + reportedDSML,
		"```tool_calls\n[{\"name\":\"exec\",\"args\":{}}]\n```\n" + reportedDSML,
		reportedDSML + "\n```tool_calls\n[{\"name\":\"exec\",\"args\":{}}]\n```",
		strings.Repeat(reportedDSML, 17),
	} {
		calls, prose, err := ParseToolCallsDetailed(input)
		if err == nil || len(calls) != 0 || prose != "" {
			t.Fatalf("partial or leaked batch: %v, %v, %q", err, calls, prose)
		}
	}
}

func TestDSMLLiteralInsideJSONIsNotExecuted(t *testing.T) {
	encoded, _ := json.Marshal([]any{map[string]any{"name": "write_file", "args": map[string]any{"content": reportedDSML}}})
	for _, input := range []string{string(encoded), "```tool_calls\n" + string(encoded) + "\n```", "```tool_calls\n[{\"name\":\"write_file\",\"args\":{\"content\":\"@@BODY:b\"}}]\n```\n```body:b\n" + reportedDSML + "\n```"} {
		calls, _, err := ParseToolCallsDetailed(input)
		if err != nil || len(calls) != 1 || calls[0].Name != "write_file" || calls[0].Args["content"] != reportedDSML {
			t.Fatalf("%v: %+v", err, calls)
		}
	}
}
