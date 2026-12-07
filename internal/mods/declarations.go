package mods

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// encoding/json matches struct field names without regard to case. The FX
// manifest and its review display use exact keys, including in auth helpers.
var fieldName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

func object(raw json.RawMessage, fields bool) (map[string]json.RawMessage, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return nil, fmt.Errorf("expected a JSON object")
	}
	seen := map[string]bool{}
	for k := range m {
		if (fields && !fieldName.MatchString(k)) || unsafeText(k) {
			return nil, fmt.Errorf("invalid declaration field %q", k)
		}
		normalized := strings.ToLower(k)
		if seen[normalized] {
			return nil, fmt.Errorf("ambiguous field %q", k)
		}
		seen[normalized] = true
	}
	return m, nil
}
func checkDeclaration(raw json.RawMessage, provider bool) error {
	m, err := object(raw, true)
	if err != nil {
		return err
	}
	for _, k := range []string{"auth", "oauth", "timeouts", "model_defaults"} {
		if m[k] != nil {
			if _, err = object(m[k], true); err != nil {
				return err
			}
		}
	}
	for _, k := range []string{"headers", "header_env", "environment", "env", "model_metadata"} {
		if m[k] == nil {
			continue
		}
		items, err := object(m[k], false)
		if err != nil {
			return err
		}
		if provider && (k == "headers" || k == "model_metadata") {
			for _, v := range items {
				if _, err = object(v, true); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
