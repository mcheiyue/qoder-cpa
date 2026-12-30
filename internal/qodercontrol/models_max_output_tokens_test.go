package qodercontrol

import "testing"

func TestParseCatalogOutputCapAcceptsOnlyPositiveInteger(t *testing.T) {
	models, err := parseCatalog([]byte(`{"data":[
		{"key":"snake","max_output_tokens":4096,"maxOutputTokens":8192},
		{"key":"camel","max_output_tokens":0,"maxOutputTokens":8192},
		{"key":"negative","max_output_tokens":-1,"maxOutputTokens":0},
		{"key":"fractional","max_output_tokens":1.5,"maxOutputTokens":2048},
		{"key":"numeric-form","max_output_tokens":1.0},
		{"key":"exponent-form","max_output_tokens":1e3},
		{"key":"unknown"}
	]}`))
	if err != nil {
		t.Fatalf("parseCatalog: %v", err)
	}
	want := map[string]int{"snake": 4096, "camel": 8192, "negative": 0, "fractional": 2048, "numeric-form": 1, "exponent-form": 1000, "unknown": 0}
	for _, model := range models {
		if got := model.MaxOutputTokens; got != want[model.ID] {
			t.Errorf("model %q MaxOutputTokens=%d, want %d", model.ID, got, want[model.ID])
		}
	}
}
