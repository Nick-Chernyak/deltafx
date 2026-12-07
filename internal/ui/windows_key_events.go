package ui

import (
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	uv "github.com/charmbracelet/ultraviolet"
)

// Bubble Tea v1 names its navigation, function and control keys the same way
// Ultraviolet names keystrokes. Keep the v1 constants (including their
// aliases for ASCII controls) for existing editor and shortcut handlers.
var terminalKeyTypes = func() map[string]tea.KeyType {
	names := map[string]tea.KeyType{
		"space":        tea.KeySpace,
		"backspace":    tea.KeyBackspace,
		"ctrl+space":   tea.KeyNull,
		"ctrl+i":       tea.KeyTab,
		"ctrl+enter":   tea.KeyCtrlJ, // same editor action as a terminal line feed
		"ctrl+m":       tea.KeyEnter,
		"ctrl+[":       tea.KeyEsc,
		"ctrl+?":       tea.KeyBackspace,
		"shift+insert": tea.KeyCtrlV,
		"ctrl+shift+v": tea.KeyCtrlV,
		"ctrl+shift+c": tea.KeyF8, // the v1 copy-selection / copy-picker binding
	}
	for k := tea.KeyNull; k <= tea.KeyCtrlUnderscore; k++ {
		names[k.String()] = k
	}
	// v1 assigns contiguous negative values to its special keys.
	for k := tea.KeyUp; k >= tea.KeyF20; k-- {
		names[k.String()] = k
	}
	return names
}()

func terminalKeyMessage(k uv.Key) tea.Msg {
	alt := k.Mod.Contains(uv.ModAlt)
	if k.Text != "" {
		// Windows reports AltGr as Ctrl+Alt. Text contains the character
		// produced by the active layout, including IME grapheme clusters.
		typ := tea.KeyRunes
		if k.Text == " " {
			typ = tea.KeySpace
		}
		return tea.KeyMsg{Type: typ, Runes: []rune(k.Text), Alt: alt && !k.Mod.Contains(uv.ModCtrl)}
	}
	// v1 stores Alt independently, including on modified navigation keys.
	k.Mod &^= uv.ModAlt
	if typ, ok := terminalKeyTypes[k.Keystroke()]; ok {
		return tea.KeyMsg{Type: typ, Alt: alt}
	}
	if alt && k.Mod&(uv.ModCtrl|uv.ModMeta|uv.ModSuper|uv.ModHyper) == 0 && unicode.IsPrint(k.Code) {
		return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{k.Code}, Alt: true}
	}
	return nil
}

func terminalInputMessage(event uv.Event) tea.Msg {
	switch e := event.(type) {
	case uv.KeyPressEvent:
		return terminalKeyMessage(e.Key())
	case uv.PasteEvent:
		return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(e.Content), Paste: true}
	case uv.WindowSizeEvent:
		return tea.WindowSizeMsg{Width: e.Width, Height: e.Height}
	case uv.FocusEvent:
		return tea.FocusMsg{}
	case uv.BlurEvent:
		return tea.BlurMsg{}
	case uv.MouseEvent:
		mouse := e.Mouse()
		msg := tea.MouseMsg{
			X: mouse.X, Y: mouse.Y, Button: tea.MouseButton(mouse.Button), // both use X11 button numbers
			Shift: mouse.Mod.Contains(uv.ModShift), Alt: mouse.Mod.Contains(uv.ModAlt), Ctrl: mouse.Mod.Contains(uv.ModCtrl),
		}
		switch e.(type) {
		case uv.MouseClickEvent, uv.MouseWheelEvent:
			msg.Action = tea.MouseActionPress
		case uv.MouseMotionEvent:
			msg.Action = tea.MouseActionMotion
		case uv.MouseReleaseEvent:
			msg.Action = tea.MouseActionRelease
		default:
			return nil
		}
		return msg
	}
	return nil
}
