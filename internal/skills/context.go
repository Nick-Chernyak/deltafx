package skills

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	catalogBytes = 16 << 10
	chunkBytes   = 20 << 10
	fileBytes    = 1 << 20
)

type Resource struct {
	Name       string `json:"name"`
	Location   string `json:"location"`
	Resource   string `json:"resource"`
	Text       string `json:"text"`
	Offset     int    `json:"offset"`
	NextOffset *int   `json:"next_offset,omitempty"`
	Complete   bool   `json:"complete"`
}

func (c Catalog) Search(query string, limit int) ([]Skill, error) {
	list, err := c.List()
	if err != nil && len(list) == 0 {
		return nil, err
	}
	query = strings.ToLower(strings.TrimSpace(query))
	if limit <= 0 {
		limit = 20
	}
	limit = min(limit, 100)
	var matches []Skill
	for _, s := range list {
		fields := strings.ToLower(s.Name + " " + s.Description + " " + s.Source)
		found := true
		for _, q := range strings.Fields(query) {
			if !strings.Contains(fields, q) {
				found = false
				break
			}
		}
		if found {
			matches = append(matches, s)
		}
	}
	rank := func(s Skill) int {
		n := strings.ToLower(s.Name)
		if n == query {
			return 0
		}
		if strings.HasPrefix(n, query) {
			return 1
		}
		return 2
	}
	slices.SortStableFunc(matches, func(a, b Skill) int { return rank(a) - rank(b) })
	return matches[:min(limit, len(matches))], nil
}

func (c Catalog) Read(name, location, resource string, offset int) (Resource, error) {
	list, err := c.List()
	if err != nil && len(list) == 0 {
		return Resource{}, err
	}
	if name == "" && location == "" {
		return Resource{}, errors.New("specify an advertised skill name or location")
	}
	var chosen *Skill
	for _, s := range list {
		if name != "" && !strings.EqualFold(name, s.Name) {
			continue
		}
		if location != "" && !strings.EqualFold(filepath.Clean(location), s.Path) {
			continue
		}
		if chosen != nil {
			return Resource{}, fmt.Errorf("more than one skill is named %q; supply its advertised location", name)
		}
		chosen = &s
	}
	if chosen == nil {
		return Resource{}, errors.New("unknown skill; search the current workspace catalog")
	}
	return read(*chosen, resource, offset)
}

func read(s Skill, resource string, offset int) (Resource, error) {
	if resource == "" {
		resource = "SKILL.md"
	}
	rel := strings.ReplaceAll(resource, "\\", "/")
	if !filepath.IsLocal(filepath.FromSlash(rel)) || strings.Contains(rel, ":") || slices.Contains(strings.Split(rel, "/"), "..") {
		return Resource{}, errors.New("skill resource must be within its skill directory")
	}
	root, err := os.OpenRoot(s.Path)
	if err != nil {
		return Resource{}, err
	}
	defer root.Close()
	f, err := root.Open(filepath.FromSlash(rel))
	if err != nil {
		return Resource{}, err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return Resource{}, err
	}
	if !stat.Mode().IsRegular() || stat.Size() > fileBytes {
		return Resource{}, fmt.Errorf("skill resource must be a regular file up to %d bytes", fileBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, fileBytes+1))
	if err != nil {
		return Resource{}, err
	}
	if len(data) > fileBytes || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return Resource{}, errors.New("skill resource must be UTF-8 text up to 1 MiB")
	}
	if offset < 0 || offset > len(data) || (offset < len(data) && !utf8.RuneStart(data[offset])) {
		return Resource{}, errors.New("invalid UTF-8 byte offset")
	}
	end := min(len(data), offset+chunkBytes)
	for end < len(data) && !utf8.RuneStart(data[end]) {
		end--
	}
	result := Resource{Name: s.Name, Location: s.Path, Resource: rel, Text: string(data[offset:end]), Offset: offset, Complete: end == len(data)}
	if !result.Complete {
		result.NextOffset = &end
	}
	return result, nil
}

// PromptContext keeps unselected skills lazy. Only explicit mentions load
// instructions; named resources remain accessible through the skill tool.
func (c Catalog) PromptContext(prompt string) (string, []string, error) {
	list, err := c.List()
	var notices []string
	if err != nil {
		notices = append(notices, "Skill discovery: "+err.Error())
	}
	if len(list) == 0 {
		return "", notices, nil
	}
	var out strings.Builder
	out.WriteString("Available skills for this workspace. Use skill_search for more results. To read full instructions or required resources call skill with a listed name and location.\n")
	for i, s := range list {
		desc := []rune(s.Description)
		if len(desc) > 190 {
			s.Description = string(desc[:190]) + "…"
		}
		j, _ := json.Marshal(s)
		if out.Len()+len(j) > catalogBytes {
			fmt.Fprintf(&out, "%d additional skills are available through skill_search.\n", len(list)-i)
			break
		}
		out.Write(j)
		out.WriteByte('\n')
	}
	for _, selection := range mentioned(prompt, list) {
		name := selection.name
		var matches []Skill
		for _, s := range list {
			if strings.EqualFold(name, s.Name) && (selection.path == "" || strings.EqualFold(selection.path, s.Path)) {
				matches = append(matches, s)
			}
		}
		if len(matches) != 1 {
			notice := fmt.Sprintf("Multiple skills are named %q. Ask which location to use.", name)
			if len(matches) == 0 {
				notice = fmt.Sprintf("The selected location for %q is no longer available.", name)
			}
			notices = append(notices, notice)
			out.WriteString(notice + "\n")
			continue
		}
		res, e := read(matches[0], "SKILL.md", 0)
		if e != nil {
			notice := fmt.Sprintf("Could not read skill %q: %v", name, e)
			notices = append(notices, notice)
			out.WriteString(notice + "\n")
			continue
		}
		if !res.Complete || out.Len()+len(res.Text) > 128<<10 {
			fmt.Fprintf(&out, "Explicitly requested skill %q at %q: load the complete instructions with the skill tool before continuing. Follow next_offset until complete.\n", name, res.Location)
			notices = append(notices, "Requested skill "+name+" · read in chunks")
			continue
		}
		b, _ := json.Marshal(res)
		out.WriteString("The user explicitly selected this skill. Follow its instructions and load its required resources for this task:\n")
		out.Write(b)
		out.WriteByte('\n')
		notices = append(notices, "Loaded skill "+name)
	}
	return out.String(), notices, nil
}

// Ignore quoted examples, Markdown code and tokens embedded in another word.
type reference struct{ name, path string }

// HasSelection uses the same workspace names and quoting rules as PromptContext.
func (c Catalog) HasSelection(text string) bool {
	list, _ := c.List()
	return len(mentioned(text, list)) > 0
}

func mentioned(prompt string, list []Skill) []reference {
	s := strings.TrimSpace(prompt)
	var names []reference
	var quote rune
	var code byte
	var codeLen int
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		if r == '`' || r == '~' {
			end := i + 1
			for end < len(s) && s[end] == s[i] {
				end++
			}
			if code == 0 && quote == 0 && (r == '`' || end-i >= 3) {
				code = s[i]
				codeLen = end - i
			} else if code == s[i] && end-i >= codeLen {
				code = 0
			}
			i = end
			continue
		}
		if code != 0 {
			i += n
			continue
		}
		if quote != 0 {
			if r == quote {
				quote = 0
			}
			i += n
			continue
		}
		if r == '"' || r == '“' || r == '‘' || (r == '\'' && (i == 0 || s[i-1] == ' ')) {
			quote = r
			if r == '“' {
				quote = '”'
			}
			if r == '‘' {
				quote = '’'
			}
			i += n
			continue
		}
		if r != '$' && !(i == 0 && r == '/') {
			i += n
			continue
		}
		if i > 0 {
			prev, _ := utf8.DecodeLastRuneInString(s[:i])
			if unicode.IsLetter(prev) || unicode.IsDigit(prev) || strings.ContainsRune("_\\/", prev) {
				i += n
				continue
			}
		}
		before := strings.ToLower(strings.TrimSpace(s[:i]))
		neg := false
		for _, end := range []string{"don't use", "do not use", "without", "don't load", "do not load", "skip", "ignore"} {
			if strings.HasSuffix(before, end) {
				neg = true
				break
			}
		}
		if neg {
			i += n
			continue
		}
		longest := ""
		for _, item := range list {
			end := i + n + len(item.Name)
			if end > len(s) || len(item.Name) <= len(longest) || !strings.EqualFold(item.Name, s[i+n:end]) {
				continue
			}
			next, _ := utf8.DecodeRuneInString(s[end:])
			if unicode.IsLetter(next) || unicode.IsDigit(next) || strings.ContainsRune("_/-", next) {
				continue
			}
			longest = item.Name
		}
		i += n + len(longest)
		if longest != "" {
			ref := reference{name: longest}
			if tail, ok := strings.CutPrefix(s[i:], "@<"); ok {
				if path, _, closed := strings.Cut(tail, ">"); closed && path != "" {
					ref.path = path
					i += len(path) + 3
				}
			}
			if !slices.Contains(names, ref) {
				names = append(names, ref)
			}
		}
	}
	return names
}
