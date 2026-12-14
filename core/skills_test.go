package core

import (
	"apexclaw/tools"
	"strings"
	"testing"
)

func TestSkillsLoadOnDemandAndRefresh(t *testing.T) {
	t.Setenv("APEXCLAW_SKILLS_DIR", t.TempDir())
	skill := tools.Skill{Name: "apk", Description: "APK workflow", Content: "UNIQUE_INSTRUCTIONS", Triggers: []string{"review apk"}}
	if err := tools.SaveSkill(skill); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"$apk", "please REVIEW APK now"} {
		if !strings.Contains(skillContext(text), skill.Content) {
			t.Fatal("not loaded", text)
		}
	}
	for _, text := range []string{"hello", "$apk-other", "$apk_extra"} {
		if strings.Contains(skillContext(text), skill.Content) {
			t.Fatal("unrelated load", text)
		}
	}
	skill.Content = "UPDATED_INSTRUCTIONS"
	if err := tools.SaveSkill(skill); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(skillContext("$apk"), skill.Content) {
		t.Fatal("stale skill")
	}
}
