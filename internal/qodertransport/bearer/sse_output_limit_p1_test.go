package bearer

import (
	"strings"
	"testing"
)

func TestSSEParser_OutputLimitErrorWithoutCode(t *testing.T) {
	event, err := NewSSEParser(strings.NewReader(`data: {"message":"range of max_tokens should be [1, 8192]"}` + "\n\n")).Parse()
	if err != nil {
		t.Fatal(err)
	}
	if event.Type != SSEError || event.StreamError == nil {
		t.Fatalf("event=%+v, want SSEError", event)
	}
	if event.StreamError.Message != "invalid_request" || event.StreamError.OutputLimit != 8192 {
		t.Fatalf("stream error=%+v, want invalid_request/output_limit=8192", event.StreamError)
	}
}

func TestSSEParser_OutputLimitBusinessError(t *testing.T) {
	event, err := NewSSEParser(strings.NewReader(`data: {"code":400,"message":"range of max_tokens should be [1, 4096]"}` + "\n\n")).Parse()
	if err != nil {
		t.Fatal(err)
	}
	if event.Type != SSEError || event.StreamError == nil || event.StreamError.Message != "invalid_request" || event.StreamError.OutputLimit != 4096 {
		t.Fatalf("event=%+v, want invalid_request/output_limit=4096", event)
	}
}

func TestSSEParser_OutputLimitTextIsNotParsedAsError(t *testing.T) {
	event, err := NewSSEParser(strings.NewReader(`data: {"choices":[{"delta":{"content":"range of max_tokens should be [1, 2048]"}}]}` + "\n\n")).Parse()
	if err != nil {
		t.Fatal(err)
	}
	if event.Type != SSETextDelta || event.StreamError != nil {
		t.Fatalf("event=%+v, want ordinary text delta", event)
	}
}
