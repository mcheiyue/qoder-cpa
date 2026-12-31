package cosy

import "testing"

func TestUsagePreservesUpstreamCredits(t *testing.T) {
	payload := `{"usage":{"prompt_tokens":110,"completion_tokens":22,"total_tokens":132,"credits":0.125,"price_factor":99}}`
	ev, ok := classifyUsage(payload)
	if !ok || ev.Usage == nil || ev.Usage.Credits == nil {
		t.Fatalf("usage credits not parsed: ok=%v usage=%+v", ok, ev.Usage)
	}
	if *ev.Usage.Credits != 0.125 {
		t.Fatalf("credits=%v, want upstream value 0.125", *ev.Usage.Credits)
	}
	if ev.Usage.PromptTokens != 110 || ev.Usage.CompletionTokens != 22 || ev.Usage.TotalTokens != 132 {
		t.Fatalf("token counts changed: %+v", *ev.Usage)
	}
}

func TestUsagePreservesExplicitZeroCredits(t *testing.T) {
	payload := `{"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2,"credits":0}}`
	ev, ok := classifyUsage(payload)
	if !ok || ev.Usage == nil || ev.Usage.Credits == nil {
		t.Fatalf("explicit zero credits lost: ok=%v usage=%+v", ok, ev.Usage)
	}
	if *ev.Usage.Credits != 0 {
		t.Fatalf("credits=%v, want explicit zero", *ev.Usage.Credits)
	}
}
