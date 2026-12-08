package ui

import "deltafx/internal/document"

func readPreviewDocument(workspace, path string, selected bool) (string, string, error) {
	if selected {
		return document.ReadSelected(workspace, path)
	}
	return document.Read(workspace, path)
}
