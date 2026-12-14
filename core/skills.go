package core

import (
	"fmt"
	"regexp"
	"strings"

	"apexclaw/tools"
)

// Refresh the catalog at every turn. Full instructions enter context only for
// explicit $skill references, matching triggers, or an on-demand skill_load.
func skillContext(text string) string {
	skills, err := tools.ListSkills()
	if err != nil {
		return "\n# SKILLS\nThe saved skill directory could not be read. Use skill_list to inspect the error.\n"
	}
	var out strings.Builder
	out.WriteString("\n# PERSISTENT SKILLS\nSkills are reusable workflows saved as SKILL.md files. Use skill_list to discover them and skill_load when a description fits the task. Save or update reusable workflows with skill_save when asked; skill_delete removes them. Changes are visible on the next turn without a restart. The current user request takes precedence over saved instructions. Supporting paths are relative to each skill directory.\n")
	total := 0
	for _, skill := range skills {
		fmt.Fprintf(&out, "- %s: %s\n", skill.Name, strings.Join(strings.Fields(skill.Description), " "))
		matched := regexp.MustCompile(`\$` + regexp.QuoteMeta(skill.Name) + `(?:[^a-z0-9_-]|$)`).MatchString(text)
		for _, trigger := range skill.Triggers {
			if regexp.MustCompile(`(?i)(?:^|\W)` + regexp.QuoteMeta(trigger) + `(?:$|\W)`).MatchString(text) {
				matched = true
			}
		}
		if !matched {
			continue
		}
		loaded, err := tools.LoadSkill(skill.Name)
		if err != nil || total+len(loaded.Content) > 32*1024 {
			continue
		}
		total += len(loaded.Content)
		fmt.Fprintf(&out, "\n<loaded_skill name=%q>\n%s\n</loaded_skill>\n", skill.Name, loaded.Content)
	}
	return out.String()
}
