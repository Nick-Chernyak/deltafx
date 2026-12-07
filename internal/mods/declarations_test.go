package mods

import (
	"strings"
	"testing"
)

func TestManifestReviewMatchesExecution(t *testing.T) {
	for _, item := range []string{
		`"mcp":{"x":{"Command":"secret" }}`,
		`"providers":{"x":{"base_url":"https://example.com","BASE_URL":"https://example.org"}}`,
		`"providers":{"x":{"auth":{"Command":["unexpected"]}}}`,
		`"providers":{"x":{"headers":{"X-Key":{"Env":"WRONG_CASE"}}}}`,
		`"mcp":{"x":{"command":"server","env":{"FOO":"a","foo":"b"}}}`,
	} {
		if _, err := decode([]byte(`{"name":"demo","version":"1",` + item + "}")); err == nil {
			t.Fatal("accepted ambiguous case", item)
		}
	}
	good := `{"name":"demo","version":"1","providers":{"p":{"headers":{"X-Key":{"env":"PRIVATE_HEADER"}}}},"mcp":{"s":{"command":"server","env":{"ENV_NAME":"${ORIGINAL:-fallback}"}}}}`
	m, err := decode([]byte(good))
	if err != nil {
		t.Fatal(err)
	}
	out := keysSummary(m)
	for _, name := range []string{"PRIVATE_HEADER", "ORIGINAL", "ENV_NAME"} {
		if !strings.Contains(out, name) {
			t.Fatal(out)
		}
	}
}
