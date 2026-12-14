package tools

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

var memoryMu sync.Mutex

func memoryPath(sender string) (string, error) {
	if sender == "" {
		return "", fmt.Errorf("no requester identity")
	}
	if GetTelegramContextFn != nil {
		if ctx := GetTelegramContextFn(sender); ctx != nil {
			if chat, ok := ctx["telegram_id"].(int64); ok {
				// Telegram request IDs include message IDs; the stored notes belong to
				// the requester and chat across requests.
				if user, ok := ctx["sender_id"].(string); ok && user != "" {
					sender = user
				}
				sender += "/telegram/" + strconv.FormatInt(chat, 10)
			}
		}
	}
	name := fmt.Sprintf("%x.json", sha256.Sum256([]byte(sender)))
	return filepath.Join(filepath.Dir(SkillsDir()), "memory", name), nil
}

func memoryLoad(path string) (map[string]string, error) {
	notes := make(map[string]string)
	file, err := os.Open(path)
	if os.IsNotExist(err) {
		return notes, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if err := json.NewDecoder(io.LimitReader(file, 512*1024)).Decode(&notes); err != nil {
		return nil, err
	}
	if notes == nil {
		notes = make(map[string]string)
	}
	return notes, nil
}

func memoryWrite(path string, notes map[string]string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, ".memory-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	err = json.NewEncoder(temp).Encode(notes)
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}

func memoryTool(action, description string, args ...ToolArg) *ToolDef {
	return &ToolDef{
		Name: "memory_" + action, Description: description, Secure: true, Sequential: true, Args: args,
		ExecuteWithContext: func(args map[string]any, sender string) string {
			path, err := memoryPath(sender)
			if err != nil {
				return "Error: " + err.Error()
			}
			memoryMu.Lock()
			defer memoryMu.Unlock()
			notes, err := memoryLoad(path)
			if err != nil {
				return "Error reading saved memory: " + err.Error()
			}
			key := strings.ToLower(String(args, "key"))
			switch action {
			case "recall":
				search := strings.ToLower(String(args, "query"))
				keys := make([]string, 0, len(notes))
				for k, v := range notes {
					if search == "" || strings.Contains(strings.ToLower(k+" "+v), search) {
						keys = append(keys, k)
					}
				}
				sort.Strings(keys)
				if len(keys) == 0 {
					return "No matching saved memories."
				}
				var out strings.Builder
				for _, k := range keys[:min(len(keys), 20)] {
					fmt.Fprintf(&out, "%s: %s\n", k, notes[k])
				}
				if len(keys) > 20 {
					out.WriteString("More matches exist; refine the query.")
				}
				return out.String()
			case "save":
				value := String(args, "value")
				if len(key) == 0 || len(key) > 100 || len(value) == 0 || len(value) > 1024 {
					return "Error: use a key of up to 100 bytes and a note of up to 1 KiB"
				}
				if _, exists := notes[key]; !exists && len(notes) >= 100 {
					return "Error: memory is full; forget an old note before adding a new one"
				}
				notes[key] = value
			case "forget":
				if _, exists := notes[key]; !exists {
					return "No saved memory with that key."
				}
				delete(notes, key)
			}
			if err := memoryWrite(path, notes); err != nil {
				return "Error writing saved memory: " + err.Error()
			}
			if action == "save" {
				return "Saved memory: " + key
			}
			return "Forgot memory: " + key
		},
	}
}

var memoryKeyArg = ToolArg{Name: "key", Type: ArgString, Description: "Short descriptive memory key.", Required: true}
var MemorySave = memoryTool("save", "Save or replace a durable note explicitly requested by the user.", memoryKeyArg,
	ToolArg{Name: "value", Type: ArgString, Description: "The durable fact or preference to remember.", Required: true})
var MemoryRecall = memoryTool("recall", "Look up saved notes for this requester and chat.",
	ToolArg{Name: "query", Type: ArgString, Description: "Search saved keys and values. Omit for a limited list."})
var MemoryForget = memoryTool("forget", "Delete a saved note by exact key.", memoryKeyArg)
