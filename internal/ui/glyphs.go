package ui

import (
	"os"
	"strings"
)

func asciiMode(setting, term string) bool {
	return setting == "1" || setting == "" && strings.EqualFold(term, "dumb")
}

var asciiMarkers = asciiMode(os.Getenv("DFX_ASCII"), os.Getenv("TERM"))
var asciiGlyphs = strings.NewReplacer(
	"›", ">", "‹", "<", "≡", "=", "▸", ">", "⌄", "v",
	"◌", "~", "✓", "+", "×", "x", "–", "-", "↺", "~", "◇", "?", "↳", ">", "○", "o", "●", "*",
	"▏", "|", "│", "|", "┃", "|", "─", "-", "┼", "+", "┌", "+",
	"·", ".", "•", "*", "▧", "#", "↑", "^", "↓", "v", "←", "<", "→", ">",
)

// Only pass UI-owned labels and markers. Transcript text, paths and tool
// output must reach their renderers unchanged.
func uiLabel(label string) string {
	if asciiMarkers {
		return asciiGlyphs.Replace(label)
	}
	return label
}
