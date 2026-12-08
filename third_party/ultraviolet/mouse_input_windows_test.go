package uv

import (
	"bytes"
	"encoding/binary"
	"testing"

	xwindows "github.com/charmbracelet/x/windows"
)

func TestWindowsWheelLeavesNextClickIntact(t *testing.T) {
	record := func(flags, state uint32) xwindows.InputRecord {
		r := xwindows.InputRecord{EventType: xwindows.MOUSE_EVENT}
		binary.LittleEndian.PutUint16(r.Event[0:2], 45)
		binary.LittleEndian.PutUint16(r.Event[2:4], 10)
		binary.LittleEndian.PutUint32(r.Event[4:8], state)
		binary.LittleEndian.PutUint32(r.Event[12:16], flags)
		return r
	}
	mode := MouseModeDrag
	reader := NewTerminalReader(nil, "xterm-256color")
	reader.MouseMode = &mode
	var wire bytes.Buffer
	reader.serializeWin32InputRecords([]xwindows.InputRecord{
		record(xwindows.MOUSE_WHEELED, 0x00780000), // +120
		record(xwindows.MOUSE_WHEELED, 0xff880000), // -120
		record(0, xwindows.FROM_LEFT_1ST_BUTTON_PRESSED),
		record(0, 0),
	}, &wire)
	want := "\x1b[<64;46;11M\x1b[<65;46;11M\x1b[<0;46;11M\x1b[<0;46;11m"
	if got := wire.String(); got != want {
		t.Errorf("wheel and click records produced %q, want %q", got, want)
	}
}
