package ui

import "deltafx/internal/document"

func readPreviewDocument(workspace, path string) (string, string, error) {
	return document.Read(workspace, path)
}
