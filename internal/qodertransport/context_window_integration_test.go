package qodertransport

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/mcheiyue/qoder-cpa/internal/qodertransport/cosy"
)

const contextTierModelConfigFixture = `{
	"key": "qfmodel",
	"max_input_tokens": 180000,
	"context_config": {
		"200K": {"token_count": 200000, "is_default": true},
		"400K": {"token_count": 400000},
		"1M": {"token_count": 1000000}
	}
}`

func decodeContextTierFixture(t *testing.T) map[string]any {
	t.Helper()
	var raw map[string]any
	if err := json.Unmarshal([]byte(contextTierModelConfigFixture), &raw); err != nil {
		t.Fatalf("decode context tier fixture: %v", err)
	}
	return raw
}

func TestResolveContextTierAdvertisedBoundaries(t *testing.T) {
	raw := decodeContextTierFixture(t)
	for _, tc := range []struct {
		name string
		est  int
		want int
	}{
		{name: "current limit still fits", est: 156521, want: 0},
		{name: "200K lower bound", est: 156522, want: 200000},
		{name: "200K upper bound", est: 173913, want: 200000},
		{name: "400K lower bound", est: 173914, want: 400000},
		{name: "400K upper bound", est: 347826, want: 400000},
		{name: "1M lower bound", est: 347827, want: 1000000},
		{name: "1M upper bound", est: 869565, want: 1000000},
		{name: "beyond largest uses existing largest fallback", est: 869566, want: 1000000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tier := cosy.ResolveContextTier(raw, tc.est)
			if tc.want == 0 {
				if tier != nil {
					t.Fatalf("ResolveContextTier(%d) = %+v, want nil", tc.est, tier)
				}
				return
			}
			if tier == nil || tier.TokenCount != tc.want {
				t.Fatalf("ResolveContextTier(%d) = %+v, want token_count %d", tc.est, tier, tc.want)
			}
		})
	}
}

func TestResolveContextTierUnknownOrMissingConfig(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  map[string]any
	}{
		{name: "missing context_config", raw: map[string]any{"max_input_tokens": 180000}},
		{name: "unusable context_config", raw: map[string]any{"max_input_tokens": 180000, "context_config": "unknown"}},
		{name: "empty tiers", raw: map[string]any{"max_input_tokens": 180000, "context_config": map[string]any{}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tier := cosy.ResolveContextTier(tc.raw, 300000); tier != nil {
				t.Fatalf("ResolveContextTier with unknown tiers = %+v, want nil", tier)
			}
		})
	}
}

func TestDefaultRequestKeepsCatalogMaxInputTokens(t *testing.T) {
	raw := decodeContextTierFixture(t)
	before, err := json.Marshal(raw)
	if err != nil {
		t.Fatalf("marshal catalog fixture: %v", err)
	}
	candidate := cosy.ResolveContextTier(raw, 300000)
	if candidate == nil || candidate.TokenCount != 400000 {
		t.Fatalf("ResolveContextTier(300000) = %+v, want 400000 candidate", candidate)
	}
	after, err := json.Marshal(raw)
	if err != nil {
		t.Fatalf("marshal catalog fixture after resolve: %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Fatalf("ResolveContextTier mutated catalog metadata: before %s, after %s", before, after)
	}

	body := buildContextTierTestBody(t, nil)
	var wire struct {
		ModelConfig struct {
			MaxInputTokens int `json:"max_input_tokens"`
		} `json:"model_config"`
		Parameters struct {
			ContextLength *int `json:"context_length"`
		} `json:"parameters"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		t.Fatalf("decode built request body: %v", err)
	}
	if wire.ModelConfig.MaxInputTokens != 180000 {
		t.Errorf("wire model_config.max_input_tokens = %d, want unchanged catalog value 180000", wire.ModelConfig.MaxInputTokens)
	}
	if wire.Parameters.ContextLength == nil || *wire.Parameters.ContextLength != 180000 {
		t.Errorf("default wire parameters.context_length = %v, want unchanged catalog value 180000", wire.Parameters.ContextLength)
	}
}

func TestBuildChatBodySerializesExplicitContextTierLength(t *testing.T) {
	for _, tc := range []struct {
		name string
		est  int
		want int
	}{
		{name: "200K", est: 160000, want: 200000},
		{name: "400K", est: 300000, want: 400000},
		{name: "1M", est: 900000, want: 1000000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tier := cosy.ResolveContextTier(decodeContextTierFixture(t), tc.est)
			if tier == nil || tier.TokenCount != tc.want {
				t.Fatalf("ResolveContextTier(%d) = %+v, want %d", tc.est, tier, tc.want)
			}

			// Test-only seam: exercise the real request builder's explicit context_length
			// serialization without implying that production currently applies this tier.
			body := buildContextTierTestBody(t, &tier.TokenCount)
			var wire struct {
				ModelConfig struct {
					MaxInputTokens int `json:"max_input_tokens"`
				} `json:"model_config"`
				Parameters struct {
					ContextLength *int `json:"context_length"`
				} `json:"parameters"`
			}
			if err := json.Unmarshal(body, &wire); err != nil {
				t.Fatalf("decode built request body: %v", err)
			}
			if wire.Parameters.ContextLength == nil || *wire.Parameters.ContextLength != tc.want {
				t.Errorf("wire parameters.context_length = %v, want %d", wire.Parameters.ContextLength, tc.want)
			}
			if wire.ModelConfig.MaxInputTokens != 180000 {
				t.Errorf("wire model_config.max_input_tokens = %d, want original catalog value 180000", wire.ModelConfig.MaxInputTokens)
			}
		})
	}
}

func buildContextTierTestBody(t *testing.T, explicitContextLength *int) []byte {
	t.Helper()
	payload, err := parseChatPayload([]byte(`{"model":"qfmodel","messages":[{"role":"user","content":"offline test"}]}`), func(string) ResolvedModel {
		return ResolvedModel{InternalID: "qfmodel", MaxInputTokens: 180000}
	})
	if err != nil {
		t.Fatalf("parseChatPayload: %v", err)
	}
	input, err := toCosyRequest(payload, StreamRequest{ID: "context-tier-test", SessionID: "offline"})
	if err != nil {
		t.Fatalf("toCosyRequest: %v", err)
	}
	if explicitContextLength != nil {
		input.Parameters.ContextLength = explicitContextLength
	}
	input.BeginAt = time.Unix(1, 0)
	body, err := cosy.BuildChatBody(input)
	if err != nil {
		t.Fatalf("BuildChatBody: %v", err)
	}
	return body
}
