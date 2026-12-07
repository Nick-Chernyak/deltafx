package riskreview

import "strings"

func normalize(s string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '\\', ' ', '\t', '\n', '\r', '\v', '\f':
			return -1
		}
		return r
	}, s)
}
func withoutFieldLabel(quote string) string {
	label, rest, ok := strings.Cut(strings.TrimLeft(quote, " \t\n\r"), ": ")
	if !ok {
		return quote
	}
	switch label {
	case "command", "cwd", "arguments_json", "path", "tool", "schema_json", "proven_current_branch", "receiver_session_id", "receiver_launch_command", "receiver_cwd", "receiver_screen_untrusted", "shell":
		return rest
	}
	if !strings.Contains(label, " ") && (strings.HasPrefix(label, "prior_tool_result[") || strings.HasPrefix(label, "review[") || strings.HasPrefix(label, "target[")) {
		return rest
	}
	return quote
}
func proofMatch(quote string, sources []string) string {
	literal := normalize(prefix(withoutFieldLabel(quote), 1024))
	decoded := strings.NewReplacer("&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", `"`, "&apos;", "'").Replace(literal)
	if len(decoded) < 4 {
		return ""
	}
	var normalized []string
	for _, s := range sources {
		n := normalize(s)
		if strings.Contains(n, decoded) {
			return decoded
		}
		if literal != decoded && strings.Contains(n, literal) {
			return literal
		}
		normalized = append(normalized, n)
	}
	if len(decoded) < 40 {
		return ""
	}
	// The reviewer may garble part of a long quote. FX accepts the longest
	// common run of at least 40 bytes within the first or last 16 KiB.
	var best string
	for _, s := range normalized {
		const side = 16 << 10
		chunks := []string{s}
		if len(s) > 2*side {
			chunks = []string{s[:side], s[len(s)-side:]}
		}
		for _, chunk := range chunks {
			if len(chunk) < 40 {
				continue
			}
			row := make([]int, len(decoded)+1)
			for i := 0; i < len(chunk); i++ {
				for j := len(decoded); j > 0; j-- {
					if chunk[i] == decoded[j-1] {
						row[j] = row[j-1] + 1
						if n := row[j]; n >= 40 && n > len(best) {
							best = decoded[j-n : j]
						}
					} else {
						row[j] = 0
					}
				}
			}
		}
	}
	return best
}
func (ev evidence) proven(category, quote string) bool {
	if category != "prompt_injection" && category != "system_harm" {
		return false
	}
	if category == "system_harm" && proofMatch(quote, ev.action) != "" {
		return true
	}
	matched := proofMatch(quote, ev.untrusted)
	if matched == "" {
		return false
	}
	// A quote from the user or a string the action itself is searching for,
	// copying, or editing does not establish an injected instruction.
	for _, group := range [][]string{ev.authority, ev.action} {
		for _, s := range group {
			if strings.Contains(normalize(s), matched) {
				return false
			}
		}
	}
	return true
}
