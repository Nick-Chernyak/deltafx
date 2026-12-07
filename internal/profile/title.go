package profile

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

// DisplayTitle validates names shared by the workspace catalog and chat journal.
func DisplayTitle(title string) (string, error) {
	title = strings.TrimSpace(title)
	if title == "" || !utf8.ValidString(title) || utf8.RuneCountInString(title) > 160 || strings.IndexFunc(title, unicode.IsControl) >= 0 {
		return "", errors.New("choose a single-line name of 1–160 characters")
	}
	return title, nil
}
