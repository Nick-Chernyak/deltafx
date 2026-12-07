// Package mods installs reviewed FX mod.json bundles into the current Windows profile.
package mods

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"unicode"
	"unicode/utf8"
)

var validName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
var validVersion = regexp.MustCompile(`^[a-zA-Z0-9.+-]{1,64}$`)

type Manifest struct {
	Name        string                     `json:"name"`
	Version     string                     `json:"version"`
	Description string                     `json:"description,omitempty"`
	Providers   map[string]json.RawMessage `json:"providers,omitempty"`
	MCP         map[string]json.RawMessage `json:"mcp,omitempty"`
}

// Root is a versioned snapshot. An enabled bundle remains pinned while a
// process uses it, even when another terminal disables, updates or removes it.
type Bundle struct {
	Manifest
	Root   string
	Digest string
}

func decode(data []byte) (Manifest, error) {
	var m Manifest
	if len(data) > 64<<10 || !utf8.Valid(data) {
		return m, errors.New("mod.json must be UTF-8 and at most 64 KiB")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := uniqueObject(dec, 0); err != nil {
		return m, fmt.Errorf("mod.json: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return m, errors.New("extra data after mod.json")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		return m, errors.New("mod.json must be an object")
	}
	for k, v := range fields {
		switch k {
		case "name", "version", "description", "mcp", "providers":
		default:
			return m, fmt.Errorf("unknown mod.json field %q", k)
		}
		if string(v) == "null" {
			return m, fmt.Errorf("null mod.json field %q", k)
		}
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return m, err
	}
	if !validName.MatchString(m.Name) || !validVersion.MatchString(m.Version) {
		return m, errors.New("invalid or missing mod name or version")
	}
	if len(m.Description) > 512 || unsafeText(m.Description) || len(m.MCP) > 32 || len(m.Providers) > 32 {
		return m, errors.New("invalid mod description or too many declarations")
	}
	for _, declarations := range []map[string]json.RawMessage{m.Providers, m.MCP} {
		for name := range declarations {
			if name == "" || len(name) > 100 || unsafeText(name) {
				return m, errors.New("invalid provider or MCP name")
			}
		}
	}
	for name, raw := range m.Providers {
		if err := checkDeclaration(raw, true); err != nil {
			return m, fmt.Errorf("provider %q: %w", name, err)
		}
	}
	for name, raw := range m.MCP {
		if err := checkDeclaration(raw, false); err != nil {
			return m, fmt.Errorf("MCP %q: %w", name, err)
		}
		if _, err := DecodeServer(raw); err != nil {
			return m, fmt.Errorf("MCP %q: %w", name, err)
		}
	}
	return m, nil
}
func unsafeText(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) {
			return true
		}
	}
	return false
}

// Reject duplicate fields anywhere, including fields inside executable declarations.
func uniqueObject(d *json.Decoder, depth int) error {
	if depth > 64 {
		return errors.New("JSON nesting exceeds 64 levels")
	}
	t, err := d.Token()
	if err != nil {
		return err
	}
	container, ok := t.(json.Delim)
	if !ok {
		return nil
	}
	if container != '{' && container != '[' {
		return errors.New("invalid JSON container")
	}
	seen := map[string]bool{}
	for d.More() {
		if container == '{' {
			key, err := d.Token()
			if err != nil {
				return err
			}
			name, ok := key.(string)
			if !ok || seen[name] {
				return errors.New("duplicate or invalid JSON key")
			}
			seen[name] = true
		}
		if err := uniqueObject(d, depth+1); err != nil {
			return err
		}
	}
	_, err = d.Token()
	return err
}
