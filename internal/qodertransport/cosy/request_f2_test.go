package cosy

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func f2WireInput() BuildRequestInput {
	return BuildRequestInput{
		RequestID: "req-1",
		SessionID: "sess-1",
		ModelKey:  "qfmodel",
		BeginAt:   time.Date(2026, 9, 28, 12, 0, 0, 0, time.UTC),
		Messages:  []ChatMessageIn{{Role: "user", Content: "hi"}},
	}
}

// Desktop default wire carries the desktop session and empty identity fields.
func TestBuildChatBodyDefaultKeepsProductionWire(t *testing.T) {
	raw, err := BuildChatBody(f2WireInput())
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	if body["session_type"] != "app" {
		t.Fatalf("session_type=%v, want app", body["session_type"])
	}
	if body["is_reply"] != true || body["is_retry"] != false || body["aliyun_user_type"] != "" {
		t.Fatalf("desktop body fields = %#v, want true/false/empty", body)
	}
}

// F2 explicit overrides reach the wire with the requested values.
func TestBuildChatBodySessionAndUserTypeOverride(t *testing.T) {
	in := f2WireInput()
	in.SessionType = "qoder"
	in.AliyunUserType = "personal_standard"
	raw, err := BuildChatBody(in)
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	if body["session_type"] != "qoder" {
		t.Fatalf("session_type=%v, want qoder", body["session_type"])
	}
	if body["aliyun_user_type"] != "personal_standard" {
		t.Fatalf("aliyun_user_type=%v, want personal_standard", body["aliyun_user_type"])
	}
}

// F2 empty-value policy: desktop keeps the field present without fabricating an account class.
func TestBuildChatBodyEmptyUserTypeStaysPresent(t *testing.T) {
	in := f2WireInput()
	in.SessionType = "qodercli"
	in.AliyunUserType = ""
	raw, err := BuildChatBody(in)
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	if value, ok := body["aliyun_user_type"]; !ok || value != "" {
		t.Fatalf("empty aliyun_user_type must stay present as empty string, got %#v", value)
	}
}

// F2 signature coverage: aliyun_user_type lives inside the signed encoded
// body, so flipping it must change the computed signature.
func TestDesktopBodyFieldsCoveredBySignature(t *testing.T) {
	raw, err := BuildChatBody(f2WireInput())
	if err != nil {
		t.Fatal(err)
	}
	parts, err := BuildHTTPRequestAt(EndpointAPI2, raw, RuntimeFields{EncryptUserInfo: "info", Key: "key"}, "req-1", "1.1.107-hotfix.5", time.Unix(1700000000, 0))
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		IsReply        bool   `json:"is_reply"`
		IsRetry        bool   `json:"is_retry"`
		AliyunUserType string `json:"aliyun_user_type"`
	}
	if err := json.Unmarshal(DecodeBody(parts.Body), &body); err != nil {
		t.Fatal(err)
	}
	if !body.IsReply || body.IsRetry || body.AliyunUserType != "" {
		t.Fatalf("signed body fields = %+v, want true/false/empty", body)
	}
	payload, err := BuildCOSYPayload("req-1", "info", "1.1.107-hotfix.5")
	if err != nil {
		t.Fatal(err)
	}
	wantSignature := SignRequest(payload, "key", parts.Date, string(parts.Body), SignPath(parts.URL))
	if !strings.HasSuffix(parts.Auth, "."+wantSignature) {
		t.Fatal("Authorization signature does not cover the final encoded desktop body")
	}
}

func TestAliyunUserTypeCoveredBySignature(t *testing.T) {
	base, err := BuildChatBody(f2WireInput())
	if err != nil {
		t.Fatal(err)
	}
	with := f2WireInput()
	with.AliyunUserType = "personal_standard"
	alt, err := BuildChatBody(with)
	if err != nil {
		t.Fatal(err)
	}
	sigBase := SignRequest("payload", "key", "1700000000", string(EncodeBody(base)), "/algo/path")
	sigAlt := SignRequest("payload", "key", "1700000000", string(EncodeBody(alt)), "/algo/path")
	if sigBase == sigAlt {
		t.Fatal("aliyun_user_type is not covered by the signature")
	}
	// The field must be inside the encoded body that gets signed.
	decoded := DecodeBody(EncodeBody(alt))
	if !strings.Contains(string(decoded), "aliyun_user_type") {
		t.Fatalf("field missing from signed body: %s", decoded)
	}
}
