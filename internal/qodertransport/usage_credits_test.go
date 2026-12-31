package qodertransport

import (
	"encoding/json"
	"testing"

	"github.com/mcheiyue/qoder-cpa/internal/qodertransport/cosy"
)

func TestCosyUsageChunkCarriesUpstreamCredits(t *testing.T) {
	credits := 0.125
	chunk, emit, err := cosyEventChunk("c1", "qoder/model-a", cosy.SSEEvent{
		Type: cosy.SSEUsage,
		Usage: &cosy.Usage{
			PromptTokens: 110, CompletionTokens: 22, TotalTokens: 132, Credits: &credits,
		},
	}, nil)
	if err != nil || !emit {
		t.Fatalf("cosyEventChunk: emit=%v err=%v", emit, err)
	}
	var out struct {
		Usage struct {
			PromptTokens     int      `json:"prompt_tokens"`
			CompletionTokens int      `json:"completion_tokens"`
			TotalTokens      int      `json:"total_tokens"`
			Credits          *float64 `json:"credits"`
		} `json:"usage"`
	}
	if err := json.Unmarshal([]byte(trimChunkData(t, chunk)), &out); err != nil {
		t.Fatalf("unmarshal chunk: %v", err)
	}
	if out.Usage.Credits == nil || *out.Usage.Credits != credits {
		t.Fatalf("credits=%v, want %v", out.Usage.Credits, credits)
	}
	if out.Usage.PromptTokens != 110 || out.Usage.CompletionTokens != 22 || out.Usage.TotalTokens != 132 {
		t.Fatalf("token counts changed: %+v", out.Usage)
	}
}
