package tools

import (
	"fmt"
	"math"
	"strconv"
)

// ValidateArgs catches model schema mistakes before a tool has side effects.
// Only unambiguous scalar conversions are accepted.
func ValidateArgs(tool *ToolDef, args map[string]any) error {
	for _, spec := range tool.Args {
		v, exists := args[spec.Name]
		if !exists || v == nil {
			if spec.Default != nil {
				args[spec.Name] = spec.Default
				continue
			}
			if spec.Required {
				return fmt.Errorf("%s requires argument %q (%s)", tool.Name, spec.Name, spec.Type)
			}
			continue
		}
		valid := false
		switch spec.Type {
		case ArgAny, "":
			valid = true
		case ArgString:
			_, valid = v.(string)
		case ArgBool:
			_, valid = v.(bool)
			if s, ok := v.(string); ok && (s == "true" || s == "false") {
				args[spec.Name] = s == "true"
				valid = true
			}
		case ArgInt, ArgFloat:
			n, ok := v.(float64)
			if s, str := v.(string); str {
				var err error
				n, err = strconv.ParseFloat(s, 64)
				ok = err == nil
			}
			valid = ok && !math.IsNaN(n) && !math.IsInf(n, 0) && (spec.Type != ArgInt || (n == math.Trunc(n) && n >= -9007199254740991 && n <= 9007199254740991))
			if valid {
				args[spec.Name] = n
			}
		case ArgList:
			_, valid = v.([]any)
		case ArgDict:
			_, valid = v.(map[string]any)
		}
		if !valid {
			return fmt.Errorf("%s argument %q must be %s", tool.Name, spec.Name, spec.Type)
		}
		if len(spec.Enum) > 0 {
			found := false
			for _, item := range spec.Enum {
				if args[spec.Name] == item {
					found = true
					break
				}
			}
			if !found {
				return fmt.Errorf("%s argument %q must be one of %v", tool.Name, spec.Name, spec.Enum)
			}
		}
	}
	return nil
}
