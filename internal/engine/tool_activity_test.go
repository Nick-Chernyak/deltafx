package engine

import (
	"deltafx/internal/conversation"
	"testing"
)

func TestToolboxShowsEffectiveCallInChatAndHistory(t *testing.T) {
	c := conversation.Call{ID: "a", Name: "toolbox", Arguments: []byte(`{"run":"read_file","arguments":{"path":"README.md"}}`)}
	want := toolStarted(c)
	if want.Text != "read_file · README.md" || want.Input != `{"path":"README.md"}` {
		t.Fatal(want)
	}
	j := journal{Messages: []conversation.Message{{Role: "assistant", Calls: []conversation.Call{c}}, {Role: "tool", CallID: "a", Text: "hello", Outcome: "finished"}}}
	var got []Event
	j.replay(func(e Event) { got = append(got, e) })
	if len(got) != 2 || got[0].Text != want.Text || got[0].Input != want.Input || got[1].ToolID != c.ID || got[1].Text != "hello" {
		t.Fatal(got)
	}
}
