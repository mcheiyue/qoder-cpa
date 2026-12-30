package qodertransport

import "testing"

func TestChatRequestUsesCatalogOutputCapOnlyWhenClientOmitsLimits(t *testing.T) {
	resolve := ModelResolver(func(string) ResolvedModel {
		return ResolvedModel{InternalID: "internal", MaxOutputTokens: 4096}
	})

	p, err := parseChatPayload(minimalJSON(""), resolve)
	if err != nil {
		t.Fatalf("parseChatPayload: %v", err)
	}
	bearer, err := toBearerRequest(p, StreamRequest{})
	if err != nil {
		t.Fatalf("toBearerRequest: %v", err)
	}
	if bearer.MaxTokens == nil || *bearer.MaxTokens != 4096 {
		t.Fatalf("bearer MaxTokens=%v, want 4096", bearer.MaxTokens)
	}
	if bearer.MaxCompletionTokens != nil {
		t.Fatalf("bearer MaxCompletionTokens=%v, want nil", bearer.MaxCompletionTokens)
	}

	cosy, err := toCosyRequest(p, StreamRequest{})
	if err != nil {
		t.Fatalf("toCosyRequest: %v", err)
	}
	if cosy.Parameters == nil || cosy.Parameters.MaxTokens == nil || *cosy.Parameters.MaxTokens != 4096 {
		t.Fatalf("cosy Parameters=%+v, want max_tokens=4096", cosy.Parameters)
	}
}

func TestChatRequestPreservesClientOutputParameterPriorityOverCatalogCap(t *testing.T) {
	resolve := ModelResolver(func(string) ResolvedModel {
		return ResolvedModel{InternalID: "internal", MaxOutputTokens: 4096}
	})

	p, err := parseChatPayload(minimalJSON(`"max_tokens":1024,"max_completion_tokens":2048`), resolve)
	if err != nil {
		t.Fatalf("parseChatPayload: %v", err)
	}
	bearer, err := toBearerRequest(p, StreamRequest{})
	if err != nil {
		t.Fatalf("toBearerRequest: %v", err)
	}
	if bearer.MaxTokens == nil || *bearer.MaxTokens != 1024 || bearer.MaxCompletionTokens == nil || *bearer.MaxCompletionTokens != 2048 {
		t.Fatalf("bearer limits: max_tokens=%v max_completion_tokens=%v", bearer.MaxTokens, bearer.MaxCompletionTokens)
	}
	cosy, err := toCosyRequest(p, StreamRequest{})
	if err != nil {
		t.Fatalf("toCosyRequest: %v", err)
	}
	if cosy.Parameters == nil || cosy.Parameters.MaxTokens == nil || *cosy.Parameters.MaxTokens != 2048 {
		t.Fatalf("cosy max_tokens=%v, want max_completion_tokens=2048", cosy.Parameters)
	}
}

func TestChatRequestClampsExplicitOutputLimitsToCatalogCap(t *testing.T) {
	resolve := ModelResolver(func(string) ResolvedModel {
		return ResolvedModel{InternalID: "internal", MaxOutputTokens: 4096}
	})
	p, err := parseChatPayload(minimalJSON(`"max_tokens":8192,"max_completion_tokens":16384`), resolve)
	if err != nil {
		t.Fatalf("parseChatPayload: %v", err)
	}

	bearer, err := toBearerRequest(p, StreamRequest{})
	if err != nil {
		t.Fatalf("toBearerRequest: %v", err)
	}
	if bearer.MaxTokens == nil || *bearer.MaxTokens != 4096 {
		t.Fatalf("bearer max_tokens=%v, want 4096", bearer.MaxTokens)
	}
	if bearer.MaxCompletionTokens == nil || *bearer.MaxCompletionTokens != 4096 {
		t.Fatalf("bearer max_completion_tokens=%v, want 4096", bearer.MaxCompletionTokens)
	}

	cosy, err := toCosyRequest(p, StreamRequest{})
	if err != nil {
		t.Fatalf("toCosyRequest: %v", err)
	}
	if cosy.Parameters == nil || cosy.Parameters.MaxTokens == nil || *cosy.Parameters.MaxTokens != 4096 {
		t.Fatalf("cosy max_tokens=%v, want max_completion_tokens capped to 4096", cosy.Parameters)
	}
}

func TestChatRequestDoesNotRaiseExplicitOutputLimitsToCatalogCap(t *testing.T) {
	resolve := ModelResolver(func(string) ResolvedModel {
		return ResolvedModel{InternalID: "internal", MaxOutputTokens: 4096}
	})
	p, err := parseChatPayload(minimalJSON(`"max_tokens":1024,"max_completion_tokens":2048`), resolve)
	if err != nil {
		t.Fatalf("parseChatPayload: %v", err)
	}
	bearer, err := toBearerRequest(p, StreamRequest{})
	if err != nil {
		t.Fatalf("toBearerRequest: %v", err)
	}
	if bearer.MaxTokens == nil || *bearer.MaxTokens != 1024 || bearer.MaxCompletionTokens == nil || *bearer.MaxCompletionTokens != 2048 {
		t.Fatalf("bearer limits: max_tokens=%v max_completion_tokens=%v", bearer.MaxTokens, bearer.MaxCompletionTokens)
	}
}

func TestChatRequestLeavesUnknownCatalogOutputCapUnchanged(t *testing.T) {
	resolve := ModelResolver(func(string) ResolvedModel {
		return ResolvedModel{InternalID: "internal"}
	})
	p, err := parseChatPayload(minimalJSON(""), resolve)
	if err != nil {
		t.Fatalf("parseChatPayload: %v", err)
	}
	bearer, err := toBearerRequest(p, StreamRequest{})
	if err != nil {
		t.Fatalf("toBearerRequest: %v", err)
	}
	if bearer.MaxTokens != nil || bearer.MaxCompletionTokens != nil {
		t.Fatalf("bearer limits=%v/%v, want both nil", bearer.MaxTokens, bearer.MaxCompletionTokens)
	}
	cosy, err := toCosyRequest(p, StreamRequest{})
	if err != nil {
		t.Fatalf("toCosyRequest: %v", err)
	}
	if cosy.Parameters != nil {
		t.Fatalf("cosy Parameters=%+v, want nil", cosy.Parameters)
	}
}
