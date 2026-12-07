package uv

import (
	"fmt"
	"strings"
	"testing"
)

func TestLookupConsumesWin32InputPackets(t *testing.T) {
	for _, tt := range []struct {
		sequence string
		code     rune
	}{{"\x1bOQ", KeyF2}, {"\x1b[A", KeyUp}} {
		var wire strings.Builder
		for _, c := range tt.sequence {
			fmt.Fprintf(&wire, "\x1b[0;0;%d;1;0;1_", c)
		}
		reader := NewTerminalReader(nil, "xterm-256color")
		n, events := reader.eventScanner.scanEvents([]byte(wire.String()), false)
		if n != wire.Len() || len(events) != 1 {
			t.Fatalf("%q consumed %d of %d bytes, events %v", tt.sequence, n, wire.Len(), events)
		}
		if key, ok := events[0].(KeyPressEvent); !ok || key.Code != tt.code {
			t.Errorf("%q decoded as %#v", tt.sequence, events[0])
		}
	}
}
