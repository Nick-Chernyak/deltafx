package providers

import "strings"

// ContextLimits uses metadata already available locally. Estimating a model
// step must never start another CLI process or fetch a catalog.
func ContextLimits(provider, model string) (window, output int) {
	if model == "default" {
		model = ""
	}
	if strings.HasPrefix(provider, "mod/") {
		if r, err := lookupMod(provider); err == nil {
			m := r.meta(model)
			return m.ContextWindow, m.MaxOutput
		}
		return 0, 0
	}
	s, _ := DisplayCatalog(provider, model)
	return s.ContextWindow, 0
}
