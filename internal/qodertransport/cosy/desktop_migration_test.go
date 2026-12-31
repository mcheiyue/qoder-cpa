package cosy

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestDesktopChatWireDefaults(t *testing.T) {
	raw, err := BuildChatBody(BuildRequestInput{
		RequestID: "req-desktop", ModelKey: "qfmodel",
		Messages: []ChatMessageIn{{Role: "user", Content: "hi"}},
		BeginAt:  time.Unix(1700000000, 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]any{
		"is_reply": true, "is_retry": false, "aliyun_user_type": "",
		"session_type": "app",
	} {
		if got, ok := body[key]; !ok || got != want {
			t.Fatalf("%s = %#v (present=%v), want Magpie desktop value %#v", key, got, ok, want)
		}
	}
	business, ok := body["business"].(map[string]any)
	if !ok || business["product"] != "app" || business["version"] != "1.1.107-hotfix.5" {
		t.Fatalf("business = %#v, want app desktop identity", body["business"])
	}
}

func TestDesktopChatHeaders(t *testing.T) {
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	tr, err := NewTransport(Config{HTTPClient: srv.Client(), Endpoint: EndpointAPI2, BaseURL: srv.URL, AllowTestEndpoint: true})
	if err != nil {
		t.Fatal(err)
	}
	body, err := BuildChatBody(BuildRequestInput{
		RequestID: "req-desktop", ModelKey: "qfmodel",
		Messages: []ChatMessageIn{{Role: "user", Content: "hi"}},
		BeginAt:  time.Unix(1700000000, 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := tr.Stream(context.Background(), StreamRequest{
		RuntimeFields: deriveTestFields(t), RequestBody: body, RequestID: "req-desktop",
	})
	if err != nil {
		t.Fatal(err)
	}
	resp.Cancel()
	for key, want := range map[string]string{
		"Cosy-ClientType": "10", "Cosy-Version": "1.1.107-hotfix.5",
		"Cosy-Scene": "app", "Cosy-Business-Product": "app",
		"Cosy-Data-Policy": "disagree",
		"Cosy-MachineOS":   "x86_64_win32",
	} {
		if got.Get(key) != want {
			t.Errorf("%s = %q, want %q", key, got.Get(key), want)
		}
	}
	if got.Get("User-Agent") == "Qoder" {
		t.Fatal("chat must retain Go's default User-Agent rather than sash identity")
	}
	if _, present := got["Cosy-Machinehostname"]; !present {
		t.Fatal("Cosy-MachineHostname header must be present, even though hostname is unavailable")
	}
}
