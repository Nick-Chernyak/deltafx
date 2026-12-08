package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"deltafx/internal/catalog"
	"deltafx/internal/engine"
	"deltafx/internal/profile"
	"deltafx/internal/ui"
)

func branchPath(trail []engine.Summary) string {
	names := make([]string, 0, len(trail))
	for _, s := range trail {
		name := s.Title
		if s.Branch != nil {
			name = s.Branch.Name
		}
		names = append(names, name)
	}
	return strings.Join(names, " › ")
}

func (a *app) branches(id string) (ui.BranchView, error) {
	w, c, err := a.info(id)
	if err != nil || c.Session == "" {
		return ui.BranchView{}, err
	}
	trail, err := engine.BranchTrail(w.Path, c.Session)
	if err != nil {
		return ui.BranchView{}, err
	}
	view := ui.BranchView{Path: branchPath(trail)}
	if len(trail) >= 2 {
		parent := trail[len(trail)-2]
		view.ParentID, view.ParentTitle = parent.ID, parent.Title
		publications, err := engine.BranchReports(w.Path, parent.ID)
		if err != nil {
			return ui.BranchView{}, err
		}
		view.Status = engine.BranchOpen
		for _, r := range publications {
			if r.SourceID == c.Session {
				view.Status = r.Status
			}
		}
	}
	children, err := engine.ListBranches(w.Path, c.Session)
	if err != nil {
		return ui.BranchView{}, err
	}
	for _, child := range children {
		row := ui.BranchItem{ID: child.Summary.ID, Name: child.Name, Status: child.Status}
		if r := child.Latest; r != nil {
			row.Report, row.PublishedAt = r.Text, r.At
		}
		view.Children = append(view.Children, row)
	}
	reports, err := engine.BranchReports(w.Path, c.Session)
	if err != nil {
		return ui.BranchView{}, err
	}
	for _, r := range reports {
		view.Reports = append(view.Reports, ui.BranchItem{ID: r.SourceID, Name: r.SourceName, Status: r.Status, Report: r.Text, PublishedAt: r.At, Deleted: r.Deleted})
	}
	return view, nil
}

func (a *app) newBranch(id, name string) (ui.State, error) {
	name, err := profile.DisplayTitle(name)
	if err != nil {
		return ui.State{}, err
	}
	w, _, err := a.info(id)
	if err != nil {
		return ui.State{}, err
	}
	var child engine.Summary
	err = a.withClient(id, time.Minute, func(_ context.Context, client *engine.Client) error {
		var createErr error
		child, createErr = client.CreateSubsession(name)
		return createErr
	})
	if err != nil {
		return ui.State{}, err
	}
	state, err := a.openBranchTab(w, child)
	if err != nil {
		return ui.State{}, fmt.Errorf("created %q; reopen it from /dx: %w", name, err)
	}
	return state, nil
}

func (a *app) openBranch(id, target string) (ui.State, error) {
	w, c, err := a.info(id)
	if err != nil {
		return ui.State{}, err
	}
	if c.Session != "" && target != "" {
		trail, err := engine.BranchTrail(w.Path, c.Session)
		if err != nil {
			return ui.State{}, err
		}
		if len(trail) >= 2 && trail[len(trail)-2].ID == target {
			return a.openBranchTab(w, trail[len(trail)-2])
		}
		children, err := engine.ListBranches(w.Path, c.Session)
		if err != nil {
			return ui.State{}, err
		}
		for _, child := range children {
			if child.Summary.ID == target {
				return a.openBranchTab(w, child.Summary)
			}
		}
	}
	return ui.State{}, errors.New("this chat has no such parent or child")
}

func (a *app) openBranchTab(w catalog.Workspace, target engine.Summary) (ui.State, error) {
	state, err := a.store.Resume(w.ID, target.ID, target.Provider, target.Title)
	if err != nil {
		return ui.State{}, err
	}
	return screenState(state), nil
}

func (a *app) publishBranch(id, publication, status, body string) error {
	w, c, err := a.info(id)
	if err != nil {
		return err
	}
	if c.Session == "" {
		return errors.New("only a subsession can publish to its parent")
	}
	_, err = engine.PublishBranchReport(w.Path, c.Session, publication, status, body)
	return err
}
