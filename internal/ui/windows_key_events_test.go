package ui

import (
	"reflect"
	"strings"
	"testing"

	"deltafx/internal/images"
	tea "github.com/charmbracelet/bubbletea"
	uv "github.com/charmbracelet/ultraviolet"
)

func TestTerminalReaderWin32WrappedF2(t *testing.T) {
	// With Win32 input mode enabled, ConPTY wraps each byte of SS3 F2
	// (ESC O Q) as a separate key-down record with virtual key code zero.
	const wire = "\x1b[0;0;27;1;0;1_\x1b[0;0;79;1;0;1_\x1b[0;0;81;1;0;1_"
	reader := uv.NewTerminalReader(strings.NewReader(wire), "xterm-256color")
	events := make(chan uv.Event, len(wire))
	if err := reader.StreamEvents(t.Context(), events); err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("got %d events for one F2 press, want 1", len(events))
	}
	if event := <-events; event != (uv.KeyPressEvent{Code: uv.KeyF2}) {
		t.Fatalf("got %#v, want F2", event)
	}
}

func TestTerminalInputKeyboard(t *testing.T) {
	tests := []struct {
		name string
		key  uv.KeyPressEvent
		want tea.KeyMsg
	}{
		{"f4", uv.KeyPressEvent{Code: uv.KeyF4}, tea.KeyMsg{Type: tea.KeyF4}},
		{"f20", uv.KeyPressEvent{Code: uv.KeyF20}, tea.KeyMsg{Type: tea.KeyF20}},
		{"ctrl+v", uv.KeyPressEvent{Code: 'v', Mod: uv.ModCtrl}, tea.KeyMsg{Type: tea.KeyCtrlV}},
		{"ctrl enter", uv.KeyPressEvent{Code: uv.KeyEnter, Mod: uv.ModCtrl}, tea.KeyMsg{Type: tea.KeyCtrlJ}},
		{"shift insert", uv.KeyPressEvent{Code: uv.KeyInsert, Mod: uv.ModShift}, tea.KeyMsg{Type: tea.KeyCtrlV}},
		{"ctrl+shift+c", uv.KeyPressEvent{Code: 'c', Mod: uv.ModCtrl | uv.ModShift}, tea.KeyMsg{Type: tea.KeyF8}},
		{"ctrl+c Cyrillic layout", uv.KeyPressEvent{Code: 'с', BaseCode: 'c', Mod: uv.ModCtrl}, tea.KeyMsg{Type: tea.KeyCtrlC}},
		{"alt enter", uv.KeyPressEvent{Code: uv.KeyEnter, Mod: uv.ModAlt}, tea.KeyMsg{Type: tea.KeyEnter, Alt: true}},
		{"shift tab", uv.KeyPressEvent{Code: uv.KeyTab, Mod: uv.ModShift}, tea.KeyMsg{Type: tea.KeyShiftTab}},
		{"ctrl+shift+left", uv.KeyPressEvent{Code: uv.KeyLeft, Mod: uv.ModCtrl | uv.ModShift}, tea.KeyMsg{Type: tea.KeyCtrlShiftLeft}},
		{"alt right", uv.KeyPressEvent{Code: uv.KeyRight, Mod: uv.ModAlt}, tea.KeyMsg{Type: tea.KeyRight, Alt: true}},
		{"space", uv.KeyPressEvent{Code: ' ', Text: " "}, tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}},
		{"Cyrillic", uv.KeyPressEvent{Code: 'ё', Text: "Ё", Mod: uv.ModShift}, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("Ё")}},
		{"AltGr", uv.KeyPressEvent{Code: 'q', Text: "@", Mod: uv.ModCtrl | uv.ModAlt}, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("@")}},
		{"IME", uv.KeyPressEvent{Code: uv.KeyExtended, Text: "👩‍💻"}, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("👩‍💻")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := terminalInputMessage(tt.key); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestCtrlEnterInsertsAtCursorUntilPlainEnterSends(t *testing.T) {
	for _, wire := range []string{"\x1b[13;5u", "\x1b[13;28;10;1;8;1_", "\x1b[13;28;13;1;8;1_", "\n"} {
		var sends, steers []string
		m := testUI(Actions{
			Send: func(_ string, s string, _ []images.Image) error {
				sends = append(sends, s)
				return nil
			},
			Steer: func(_ string, s string, _ []images.Image) error {
				steers = append(steers, s)
				return nil
			},
		})
		var decoder uv.EventDecoder
		_, modified := decoder.Decode([]byte(wire))
		_, enter := decoder.Decode([]byte("\r"))
		for _, draft := range []string{"аб", "вг"} {
			m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(draft)})
			m.Update(tea.KeyMsg{Type: tea.KeyLeft})
			m.Update(terminalInputMessage(modified))
			want := string([]rune(draft)[0]) + "\n" + string([]rune(draft)[1])
			if got := string(m.threads["one"].draft.text); got != want || len(steers) != 0 {
				t.Fatalf("key %q: draft=%q, steer=%v", wire, got, steers)
			}
			m.Update(terminalInputMessage(enter))
		}
		if !reflect.DeepEqual(sends, []string{"а\nб"}) || !reflect.DeepEqual(steers, []string{"в\nг"}) {
			t.Fatalf("key %q: send=%v steer=%v", wire, sends, steers)
		}
	}
}

func TestTerminalInputMouse(t *testing.T) {
	var decoder uv.EventDecoder
	for _, test := range []struct {
		wire string
		want tea.MouseMsg
	}{
		{"\x1b[<0;2;3M", tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress}},
		{"\x1b[<32;2;3M", tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionMotion}},
		{"\x1b[<0;2;3m", tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease}},
		{"\x1b[<64;2;3M", tea.MouseMsg{Button: tea.MouseButtonWheelUp, Action: tea.MouseActionPress}},
		{"\x1b[<81;2;3M", tea.MouseMsg{Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress, Ctrl: true}},
	} {
		want := test.want
		want.X, want.Y = 1, 2
		_, event := decoder.Decode([]byte(test.wire))
		if got := terminalInputMessage(event); got != want {
			t.Errorf("%q: got %#v, want %#v", test.wire, got, want)
		}
	}
}

func TestTerminalInputPasteResizeAndKeyRelease(t *testing.T) {
	for _, text := range []string{"", "/exit\nёж\n⌨️"} {
		msg, ok := terminalInputMessage(uv.PasteEvent{Content: text}).(tea.KeyMsg)
		if !ok || !msg.Paste || msg.Type != tea.KeyRunes || string(msg.Runes) != text {
			t.Fatalf("paste %q translated to %#v", text, msg)
		}
	}
	if got := terminalInputMessage(uv.WindowSizeEvent{Width: 120, Height: 45}); got != (tea.WindowSizeMsg{Width: 120, Height: 45}) {
		t.Fatalf("resize translated to %#v", got)
	}
	for _, e := range []uv.Event{uv.PasteStartEvent{}, uv.PasteEndEvent{}, uv.KeyReleaseEvent{Code: 'v', Mod: uv.ModCtrl}, uv.KeyPressEvent{Code: uv.KeyRightAlt}} {
		if got := terminalInputMessage(e); got != nil {
			t.Fatalf("%#v unexpectedly sent %#v", e, got)
		}
	}
}
