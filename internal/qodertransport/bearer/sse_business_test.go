package bearer

import (
	"strings"
	"testing"
)

func parseBusinessTest(t *testing.T, payload string) SSEEvent {
	t.Helper()
	evt, err := NewSSEParser(strings.NewReader("data: " + payload + "\n\n")).Parse()
	if err != nil {
		t.Fatal(err)
	}
	return evt
}

func TestSSEParser_BusinessError10605(t *testing.T) {
	evt := parseBusinessTest(t, `{"code":10605,"message":"queue_full"}`)
	if evt.Type != SSEError || evt.StreamError == nil || evt.StreamError.Code != 10605 || evt.StreamError.Message != "queue_unavailable" {
		t.Fatalf("event=%+v", evt)
	}
}

func TestSSEParser_BusinessErrorAccessDenied(t *testing.T) {
	evt := parseBusinessTest(t, `{"code":112,"message":"access denied"}`)
	if evt.Type != SSEError || evt.StreamError == nil || evt.StreamError.Code != 112 || evt.StreamError.Message != "access_denied" {
		t.Fatalf("event=%+v", evt)
	}
}

func TestSSEParser_BusinessErrorStringCode(t *testing.T) {
	evt := parseBusinessTest(t, `{"code":"429","message":"rate limited"}`)
	if evt.Type != SSEError || evt.StreamError == nil || evt.StreamError.Code != 429 || evt.StreamError.Message != "rate_limited" {
		t.Fatalf("event=%+v", evt)
	}
}

func TestSSEParser_TextRateLimitPhrases(t *testing.T) {
	for _, text := range []string{"available upstream accounts are rate limited", "available upstream accounts are rate-limited"} {
		evt := parseBusinessTest(t, `{"choices":[{"delta":{"content":"`+text+`"}}]}`)
		if evt.Type != SSEError || evt.StreamError == nil || evt.StreamError.Code != 429 || evt.StreamError.Message != "rate_limited" {
			t.Fatalf("text=%q event=%+v", text, evt)
		}
	}
}

func TestSSEParser_BusinessError5xx(t *testing.T) {
	evt := parseBusinessTest(t, `{"code":503,"message":"service unavailable"}`)
	if evt.Type != SSEError || evt.StreamError == nil || evt.StreamError.Code != 503 || evt.StreamError.Message != "upstream_error" {
		t.Fatalf("event=%+v", evt)
	}
}

func TestSSEParser_QuotaClassificationPreservesAuthenticationAndContent(t *testing.T) {
	tests := []struct {
		name    string
		payload string
		kind    SSEEventType
		code    int
		message string
	}{
		{"daily allowance", `{"code":10010,"message":"Daily allowance exhausted"}`, SSEError, 10010, "daily_limit_exceeded"},
		{"user quota", `{"code":10010,"message":"user quota exhausted"}`, SSEError, 10010, "daily_limit_exceeded"},
		{"authentication code wins", `{"code":105,"message":"Daily allowance exhausted"}`, SSEError, 105, "access_denied"},
		{"other business code unchanged", `{"code":110,"message":"Daily allowance exhausted"}`, SSEError, 110, "upstream_error"},
		{"ordinary response content", `{"choices":[{"delta":{"content":"Daily allowance exhausted"}}]}`, SSETextDelta, 0, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			evt := parseBusinessTest(t, tt.payload)
			if evt.Type != tt.kind {
				t.Fatalf("event type: got %v, want %v", evt.Type, tt.kind)
			}
			if tt.kind == SSETextDelta {
				if evt.TextDelta == nil || evt.TextDelta.Content != "Daily allowance exhausted" {
					t.Fatalf("content delta: %+v", evt.TextDelta)
				}
				return
			}
			if evt.StreamError == nil || evt.StreamError.Code != tt.code || evt.StreamError.Message != tt.message {
				t.Fatalf("stream error: %+v", evt.StreamError)
			}
		})
	}
}
