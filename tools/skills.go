package tools

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

//go:embed builtin/persistent-memory/SKILL.md
var persistentMemorySkill string

const maxSkillBytes = 32 * 1024

var skillNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`)
var skillStoreMu sync.RWMutex

type Skill struct {
	Name        string   `yaml:"name" json:"name"`
	Description string   `yaml:"description" json:"description"`
	Triggers    []string `yaml:"triggers,omitempty" json:"triggers,omitempty"`
	Content     string   `yaml:"-" json:"-"`
}

func SkillsDir() string {
	if dir := os.Getenv("APEXCLAW_SKILLS_DIR"); dir != "" {
		return dir
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".apexclaw", "skills")
}

func readSkill(root *os.Root, name string) (Skill, error) {
	var skill Skill
	if !skillNameRE.MatchString(name) {
		return skill, fmt.Errorf("invalid skill name")
	}
	info, err := root.Lstat(filepath.Join(name, "SKILL.md"))
	if err != nil {
		return skill, err
	}
	if !info.Mode().IsRegular() {
		return skill, fmt.Errorf("skill must be a regular file")
	}
	f, err := root.Open(filepath.Join(name, "SKILL.md"))
	if err != nil {
		return skill, err
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return skill, fmt.Errorf("skill must be a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxSkillBytes+1))
	if err != nil {
		return skill, err
	}
	if len(data) > maxSkillBytes {
		return skill, fmt.Errorf("skill exceeds 32 KiB")
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return skill, fmt.Errorf("SKILL.md needs YAML name and description frontmatter")
	}
	end := strings.Index(text[4:], "\n---\n")
	if end < 0 {
		return skill, fmt.Errorf("incomplete skill frontmatter")
	}
	if err := yaml.Unmarshal([]byte(text[4:4+end]), &skill); err != nil {
		return skill, fmt.Errorf("invalid skill frontmatter: %w", err)
	}
	skill.Content = strings.TrimSpace(text[4+end+5:])
	if skill.Name != name || strings.TrimSpace(skill.Description) == "" || len(skill.Description) > 500 || skill.Content == "" {
		return skill, fmt.Errorf("skill needs a matching name, short description, and instructions")
	}
	if len(skill.Triggers) > 20 {
		return skill, fmt.Errorf("too many skill triggers")
	}
	for _, trigger := range skill.Triggers {
		if len(strings.TrimSpace(trigger)) < 2 || len(trigger) > 80 {
			return skill, fmt.Errorf("skill triggers must be 2 to 80 characters")
		}
	}
	return skill, nil
}

func ListSkills() ([]Skill, error) {
	skillStoreMu.RLock()
	defer skillStoreMu.RUnlock()
	root, err := os.OpenRoot(SkillsDir())
	if os.IsNotExist(err) {
		skill, err := builtinMemorySkill()
		skill.Content = ""
		return []Skill{skill}, err
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, err
	}
	skills := []Skill{}
	for _, entry := range entries {
		if !entry.IsDir() || !skillNameRE.MatchString(entry.Name()) {
			continue
		}
		skill, err := readSkill(root, entry.Name())
		if err == nil {
			skill.Content = ""
			skills = append(skills, skill)
		}
		if len(skills) >= 100 {
			break
		}
	}
	found := false
	for _, skill := range skills {
		if skill.Name == "persistent-memory" {
			found = true
			break
		}
	}
	if !found {
		skill, err := builtinMemorySkill()
		if err != nil {
			return nil, err
		}
		skill.Content = ""
		skills = append(skills, skill)
	}
	sort.Slice(skills, func(i, j int) bool { return skills[i].Name < skills[j].Name })
	return skills, nil
}

func builtinMemorySkill() (Skill, error) {
	header, body, ok := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(strings.ReplaceAll(persistentMemorySkill, "\r\n", "\n"), "\ufeff"), "---\n"), "\n---\n")
	if !ok {
		return Skill{}, fmt.Errorf("invalid built-in persistent memory skill")
	}
	var skill Skill
	if err := yaml.Unmarshal([]byte(header), &skill); err != nil {
		return skill, err
	}
	skill.Content = strings.TrimSpace(body)
	return skill, nil
}

func LoadSkill(name string) (Skill, error) {
	skillStoreMu.RLock()
	defer skillStoreMu.RUnlock()
	root, err := os.OpenRoot(SkillsDir())
	if err == nil {
		defer root.Close()
		skill, readErr := readSkill(root, name)
		if readErr == nil || name != "persistent-memory" || !os.IsNotExist(readErr) {
			return skill, readErr
		}
	} else if name != "persistent-memory" || !os.IsNotExist(err) {
		return Skill{}, err
	}
	return builtinMemorySkill()
}

func SaveSkill(skill Skill) error {
	if !skillNameRE.MatchString(skill.Name) {
		return fmt.Errorf("use a lowercase skill name with letters, digits, hyphens or underscores")
	}
	header, err := yaml.Marshal(skill)
	if err != nil {
		return err
	}
	data := []byte("---\n" + string(header) + "---\n\n" + strings.TrimSpace(skill.Content) + "\n")
	if len(data) > maxSkillBytes {
		return fmt.Errorf("skill exceeds 32 KiB")
	}
	skillStoreMu.Lock()
	defer skillStoreMu.Unlock()
	if err := os.MkdirAll(SkillsDir(), 0700); err != nil {
		return err
	}
	root, err := os.OpenRoot(SkillsDir())
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.MkdirAll(skill.Name, 0700); err != nil {
		return err
	}
	// Validate the complete new file before replacing the existing skill.
	// The temporary directory stays inside the rooted store, including on Windows.
	tmp, err := os.MkdirTemp(SkillsDir(), ".skill-")
	if err != nil {
		return err
	}
	defer func() {
		_ = os.Remove(filepath.Join(tmp, skill.Name, "SKILL.md"))
		_ = os.Remove(filepath.Join(tmp, skill.Name))
		_ = os.Remove(tmp)
	}()
	if err := os.Mkdir(filepath.Join(tmp, skill.Name), 0700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(tmp, skill.Name, "SKILL.md"), data, 0600); err != nil {
		return err
	}
	check, err := os.OpenRoot(tmp)
	if err != nil {
		return err
	}
	_, err = readSkill(check, skill.Name)
	check.Close()
	if err != nil {
		return err
	}
	return root.Rename(filepath.Join(filepath.Base(tmp), skill.Name, "SKILL.md"), filepath.Join(skill.Name, "SKILL.md"))
}

func DeleteSkill(name string) error {
	if !skillNameRE.MatchString(name) {
		return fmt.Errorf("invalid skill name")
	}
	skillStoreMu.Lock()
	defer skillStoreMu.Unlock()
	root, err := os.OpenRoot(SkillsDir())
	if err != nil {
		return err
	}
	defer root.Close()
	// Delete the instructions only; keep supporting files intact.
	return root.Remove(filepath.Join(name, "SKILL.md"))
}

var SkillList = &ToolDef{Name: "skill_list", Description: "Discover saved skills and their triggers. Skills persist across restarts and can change without restarting.", Execute: func(map[string]any) string {
	skills, err := ListSkills()
	if err != nil {
		return "Error: " + err.Error()
	}
	b, _ := json.Marshal(skills)
	return string(b)
}}
var SkillLoad = &ToolDef{Name: "skill_load", Description: "Load a relevant skill's instructions on demand. Follow them for the current task; the current user request takes precedence.", MaxOutput: 40 * 1024, Args: []ToolArg{{Name: "name", Type: ArgString, Required: true}}, Execute: func(args map[string]any) string {
	skill, err := LoadSkill(String(args, "name"))
	if err != nil {
		return "Error: " + err.Error()
	}
	return "Skill: " + skill.Name + "\nDirectory: " + filepath.Join(SkillsDir(), skill.Name) + "\n" + skill.Description + "\n\n" + skill.Content
}}
var SkillSave = &ToolDef{Name: "skill_save", Description: "Create or update a persistent reusable skill when the user asks to save a workflow. Use short trigger phrases to auto-load it on matching future requests.", Secure: true, Sequential: true, Args: []ToolArg{
	{Name: "name", Type: ArgString, Required: true}, {Name: "description", Type: ArgString, Required: true}, {Name: "content", Type: ArgString, Required: true}, {Name: "triggers", Type: ArgList},
}, Execute: func(args map[string]any) string {
	skill := Skill{Name: String(args, "name"), Description: String(args, "description"), Content: String(args, "content")}
	if list, ok := args["triggers"].([]any); ok {
		for _, v := range list {
			s, ok := v.(string)
			if !ok {
				return "Error: triggers must be strings"
			}
			skill.Triggers = append(skill.Triggers, s)
		}
	}
	if err := SaveSkill(skill); err != nil {
		return "Error: " + err.Error()
	}
	return "Saved skill " + skill.Name + ". It is available immediately and persists across restarts."
}}
var SkillDelete = &ToolDef{Name: "skill_delete", Description: "Remove a saved skill when the user asks to delete it.", Secure: true, Sequential: true, Args: []ToolArg{{Name: "name", Type: ArgString, Required: true}}, Execute: func(args map[string]any) string {
	if err := DeleteSkill(String(args, "name")); err != nil {
		return "Error: " + err.Error()
	}
	return "Skill removed."
}}
