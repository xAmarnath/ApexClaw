package core

import (
	"errors"
	"github.com/xAmarnath/gogram/telegram"
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"
)

func TestTelegramCodePreservation(t *testing.T) {
	cases := []struct{ in, want string }{
		{"````text\n```literal```\n````", "```literal```\n"},
		{"~~~text\nx < y\n~~~", "x < y\n"},
		{"unfinished <broken", "unfinished <broken"},
		{"```go\nif a < b { print(\"**literal** __name__ & <b>\") }\n```", `if a < b { print("**literal** __name__ & <b>") }` + "\n"},
		{"`a_b **c** <tag>`", "a_b **c** <tag>"},
		{"<pre><code>x &lt; y **z**</code></pre>", "x < y **z**"},
		{"<b>hello <i>world</b>", "hello world"},
		{"<pre>**x**\n\n  y</pre>", "**x**\n\n  y"},
		{"<unknown>x</unknown>", "<unknown>x</unknown>"},
	}
	for _, tt := range cases {
		got := telegramHTML(tt.in)
		if telegramPlain(got) != tt.want {
			t.Errorf("%q -> %q want %q", tt.in, got, tt.want)
		}
		if _, _, err := telegram.ParseHTMLToTags(got); err != nil {
			t.Error(err)
		}
	}
}

func TestTelegramSplitLossless(t *testing.T) {
	input := telegramHTML("<b><i>" + strings.Repeat("\U0001D11E?? &amp; a ", 1100) + "</i></b><pre>" + strings.Repeat("a &lt; b\n", 900) + "</pre>")
	chunks := splitTelegramHTML(input, 3800)
	if len(chunks) < 2 {
		t.Fatal("not split")
	}
	var combined strings.Builder
	for _, chunk := range chunks {
		plain := telegramPlain(chunk)
		if !utf8.ValidString(chunk) || len(utf16.Encode([]rune(plain))) > 3800 {
			t.Fatal("invalid size/unicode")
		}
		if canonicalTelegramHTML(chunk) != chunk {
			t.Fatal("unbalanced chunk")
		}
		parsed, _, err := telegram.ParseHTMLToTags(chunk)
		if err != nil || parsed != strings.TrimSpace(plain) {
			t.Fatalf("gogram parse: %v", err)
		}
		combined.WriteString(plain)
	}
	if combined.String() != telegramPlain(input) {
		t.Fatal("split lost content")
	}
}

func TestTelegramCleanupPreservesCodeLines(t *testing.T) {
	in := "```text\n  same\n  same\n\n  end\n```"
	if cleanResultForTelegram(in) != in {
		t.Fatal("cleanup changed code")
	}
}

func TestTelegramFallbackOnlyDefiniteErrors(t *testing.T) {
	for _, s := range []string{"network timeout", "connection reset", "cannot parse upstream response"} {
		if telegramFormatError(errors.New(s)) {
			t.Fatal(s)
		}
	}
	if !telegramFormatError(errors.New("ENTITY_BOUNDS_INVALID")) {
		t.Fatal("missing formatting rejection")
	}
	if _, err := prepareTelegramCaption(strings.Repeat("\U0001D11E", 513)); err == nil {
		t.Fatal("oversize caption accepted")
	}
}

func TestTelegramFormattingUsesSupportedEntities(t *testing.T) {
	got := telegramHTML("<ol start='3'><li><strong>First</strong></li><li>Second</li></ol>\n" +
		"<pre><code class='language-go'>x &lt; y</code></pre>" +
		"<blockquote expandable>Quote</blockquote><span class='tg-spoiler'>Hidden</span><foo>Plain</foo>")
	if strings.Contains(got, "<li") || !strings.Contains(got, "3. <b>First</b>\n4. Second") ||
		!strings.Contains(got, "&lt;foo&gt;Plain&lt;/foo&gt;") {
		t.Fatalf("unexpected normalized output: %q", got)
	}
	plain, tags, err := telegram.ParseHTMLToTags(got)
	if err != nil || !strings.Contains(plain, "x < y") {
		t.Fatalf("invalid formatted output: %q %v", plain, err)
	}
	found := map[string]bool{}
	for _, tag := range tags {
		found[tag.Type] = true
		if tag.Type == "pre" && tag.Attrs["language"] != "go" {
			t.Fatalf("code language lost: %#v", tag.Attrs)
		}
	}
	for _, kind := range []string{"b", "pre", "blockquote", "spoiler"} {
		if !found[kind] {
			t.Fatalf("missing %s entity", kind)
		}
	}
	fenced := telegramHTML("```python\n" + strings.Repeat("x", 30) + "\n```")
	for _, part := range splitTelegramHTML(fenced, 12) {
		if !strings.Contains(part, `class="language-python"`) {
			t.Fatalf("split dropped code language: %q", part)
		}
	}
}
