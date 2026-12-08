package ui

import "testing"

func TestPreviewEventRespectsActiveTabAndDismissal(t *testing.T) {
	m := testUI(Actions{})
	id := activeChat(m.workspace()).ID
	event := Event{Kind: "show_document", ChatID: "unrelated", Path: "README.md", Text: "# Guide"}
	m.update(streamEvent{event})
	if m.visibleDocument() != nil {
		t.Fatal("background event took over preview")
	}
	event.ChatID = id
	m.update(streamEvent{event})
	d := m.visibleDocument()
	if d == nil || d.body.text != event.Text {
		t.Fatal("preview did not consume validated content")
	}
	m.documentAction(d, 2)
	m.update(streamEvent{event})
	if m.visibleDocument() != nil {
		t.Fatal("agent reopened dismissed document")
	}
	if m.openDocument(event.Path, "", false) == nil {
		t.Fatal("manual reopen blocked")
	}
}
