package tools

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSkillsPersistenceAndValidation(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APEXCLAW_SKILLS_DIR", dir)
	skill := Skill{Name: "apk-review", Description: "Inspect APK files", Content: "Read the manifest first.", Triggers: []string{"review apk"}}
	if err := SaveSkill(skill); err != nil {
		t.Fatal(err)
	}
	skill.Content = "Read metadata, then code."
	if err := SaveSkill(skill); err != nil {
		t.Fatal(err)
	}
	got, err := LoadSkill(skill.Name)
	if err != nil || got.Content != skill.Content {
		t.Fatal(got, err)
	}
	invalid := skill
	invalid.Description = ""
	if err := SaveSkill(invalid); err == nil {
		t.Fatal("accepted empty description")
	}
	got, err = LoadSkill(skill.Name)
	if err != nil || got.Content != skill.Content {
		t.Fatal("invalid update corrupted prior skill", err)
	}
	list, err := ListSkills()
	if err != nil || len(list) != 2 || list[0].Content != "" || list[1].Name != "persistent-memory" {
		t.Fatal(list, err)
	}
	for _, name := range []string{"../escape", "/absolute", "x/y", "UPPER"} {
		if _, err := LoadSkill(name); err == nil {
			t.Fatal(name)
		}
		if err := DeleteSkill(name); err == nil {
			t.Fatal(name)
		}
		invalid.Name = name
		if err := SaveSkill(invalid); err == nil {
			t.Fatal(name)
		}
	}
	support := filepath.Join(dir, skill.Name, "notes.txt")
	if err := os.WriteFile(support, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := DeleteSkill(skill.Name); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(support); err != nil {
		t.Fatal("deleted supporting file", err)
	}
	list, err = ListSkills()
	if err != nil || len(list) != 1 || list[0].Name != "persistent-memory" {
		t.Fatal(list, err)
	}
}
