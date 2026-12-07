package main

import (
	"fmt"

	"deltafx/internal/engine"
	"deltafx/internal/images"
	"deltafx/internal/ui"
)

func composerInput(f engine.Followup) *ui.Input {
	d := &ui.Input{ID: f.ID, Text: f.Text}
	for i, pic := range f.Images {
		name := pic.Name
		if name == "" {
			name = fmt.Sprintf("Image %d", i+1)
		}
		d.Images = append(d.Images, images.Image{Name: name, MIME: pic.MIME, Data: pic.Data})
	}
	return d
}

func (a *app) restoreInputs(id string, c *engine.Client) {
	list, err := c.RecoverInputs()
	if err != nil {
		a.emit(ui.Event{ChatID: id, Kind: "notice", Text: "Could not restore pending input: " + err.Error()})
		return
	}
	for _, f := range list {
		a.emit(ui.Event{ChatID: id, Kind: "restore-input", SessionID: c.ID, Prompt: composerInput(f)})
	}
}

func (a *app) withdraw(id string) (*ui.Input, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	p := a.chats[id]
	if p == nil || p.client == nil || p.steering == nil {
		return nil, nil
	}
	forget := func(id string) error { return engine.ForgetInput(p.client.ID, id) }
	if n := len(p.late); n != 0 {
		f := p.late[n-1]
		if err := forget(f.ID); err != nil {
			return nil, err
		}
		p.late[n-1] = engine.Followup{}
		p.late = p.late[:n-1]
		return composerInput(f), nil
	}
	f, ok, err := p.steering.Withdraw(forget)
	if !ok {
		return nil, err
	}
	return composerInput(f), nil
}
