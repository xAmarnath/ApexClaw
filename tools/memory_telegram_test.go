package tools

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestPersistentMemorySkillAndStorage(t *testing.T) {
	t.Setenv("APEXCLAW_SKILLS_DIR", filepath.Join(t.TempDir(), "skills"))
	skill, err := LoadSkill("persistent-memory")
	if err != nil || !strings.Contains(skill.Content, "memory_save") {
		t.Fatal(err, skill)
	}
	args := map[string]any{"key": "Reply style", "value": "Keep status updates brief"}
	if got := MemorySave.ExecuteWithContext(args, "requester1"); !strings.HasPrefix(got, "Saved") {
		t.Fatal(got)
	}
	args["value"] = "Use concise status updates"
	if got := MemorySave.ExecuteWithContext(args, "requester1"); !strings.HasPrefix(got, "Saved") {
		t.Fatal(got)
	}
	query := map[string]any{"query": "reply style"}
	if got := MemoryRecall.ExecuteWithContext(query, "requester1"); !strings.Contains(got, "Use concise status updates") {
		t.Fatal(got)
	}
	if got := MemoryRecall.ExecuteWithContext(query, "requester2"); !strings.HasPrefix(got, "No matching") {
		t.Fatal(got)
	}
	if got := MemoryForget.ExecuteWithContext(args, "requester1"); !strings.HasPrefix(got, "Forgot") {
		t.Fatal(got)
	}
	if got := MemoryRecall.ExecuteWithContext(query, "requester1"); !strings.HasPrefix(got, "No matching") {
		t.Fatal(got)
	}
}

func TestTelegramMessageLinks(t *testing.T) {
	for _, test := range []struct {
		link, peer  string
		id, comment int32
	}{
		{"t.me/channel_name/123", "@channel_name", 123, 0},
		{"https://t.me/s/channel_name/45", "@channel_name", 45, 0},
		{"https://t.me/c/1234567890/14/321", "-1001234567890", 321, 0},
		{"https://t.me/channel_name/1?comment=2", "@channel_name", 1, 2},
	} {
		peer, id, comment, err := parseTelegramMessageLink(test.link)
		if err != nil || peer != test.peer || id != test.id || comment != test.comment {
			t.Errorf("%s: %s %d %d %v", test.link, peer, id, comment, err)
		}
	}
	for _, link := range []string{"https://t.me.evil.invalid/a/1", "https://t.me/+invite", "https://t.me/c/123/0", "https://t.me/channel/42?comment=-9"} {
		if _, _, _, err := parseTelegramMessageLink(link); err == nil {
			t.Errorf("accepted %s", link)
		}
	}
}
