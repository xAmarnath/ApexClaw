package core

import "sort"

func codeBuddySchemas(tools []*ToolDef) []map[string]any {
	sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })
	schemas := make([]map[string]any, 0, len(tools))
	for _, tool := range tools {
		properties := make(map[string]any, len(tool.Args))
		required := make([]string, 0)
		for _, arg := range tool.Args {
			schema := map[string]any{"description": arg.Description}
			switch arg.Type {
			case "any":
			case "int":
				schema["type"] = "integer"
			case "bool":
				schema["type"] = "boolean"
			case "float":
				schema["type"] = "number"
			case "list":
				schema["type"] = "array"
				schema["items"] = map[string]any{"type": "string"}
			case "dict":
				schema["type"] = "object"
			default:
				schema["type"] = "string"
			}
			if len(arg.Enum) > 0 {
				schema["enum"] = arg.Enum
			}
			if arg.Required {
				required = append(required, arg.Name)
			}
			properties[arg.Name] = schema
		}
		schemas = append(schemas, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        tool.Name,
				"description": tool.Description,
				"parameters": map[string]any{
					"type": "object", "properties": properties, "required": required, "additionalProperties": false,
				},
			},
		})
	}
	return schemas
}
