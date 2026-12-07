package providers

import (
	"context"
	"strings"
)

// ImageModels resolves the same default model as the configured transport.
// Built-in routes support image input. Installed routes can explicitly
// select a text-only model and name a separate model for the vision tool.
func ImageModels(ctx context.Context, provider, model string) (native bool, vision string, err error) {
	if !strings.HasPrefix(provider, "mod/") {
		return true, "", nil
	}
	r, err := lookupMod(provider)
	if err != nil {
		return false, "", err
	}
	if model == "" || model == "default" {
		selected, err := r.selection(ctx, "")
		if err != nil {
			return false, "", err
		}
		model = selected.Model
	}
	m := r.meta(model)
	return m.Vision == nil || *m.Vision, r.VisionModel, nil
}
