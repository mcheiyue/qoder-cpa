package main

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/mcheiyue/qoder-cpa/internal/qodercontrol"
	"github.com/mcheiyue/qoder-cpa/internal/qodertransport"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestModelProviderPublishesOutputTokenLimitAndStoresItPerAuthID(t *testing.T) {
	previousCall := hostJSONCall
	previousService := defaultAuthService
	t.Cleanup(func() { hostJSONCall, defaultAuthService = previousCall, previousService })
	defaultAuthService.controlConfig = qodercontrol.Config{BaseURL: "https://qoder.test", AllowedHosts: []string{"qoder.test"}}
	hostJSONCall = func(_ string, _ any) (json.RawMessage, error) {
		return json.Marshal(pluginapi.HTTPResponse{
			StatusCode: http.StatusOK,
			Body:       []byte(`{"data":[{"key":"m1","name":"Model 1","max_output_tokens":4096}]}`),
		})
	}
	data := modelTestAuth(t)
	authID := "auth-output-cap"
	raw, _ := json.Marshal(rpcAuthModelRequest{
		AuthModelRequest: pluginapi.AuthModelRequest{AuthID: authID, AuthProvider: "qoder", StorageJSON: data.StorageJSON},
		HostCallbackID:   "cb-output-cap",
	})
	envelope, err := handleMethod(pluginabi.MethodModelForAuth, raw)
	if err != nil {
		t.Fatal(err)
	}
	result := decodeResult[pluginapi.ModelResponse](t, envelope)
	if len(result.Models) != 1 || result.Models[0].OutputTokenLimit != 4096 {
		t.Fatalf("models=%+v, want one model with OutputTokenLimit=4096", result.Models)
	}
	meta, ok := defaultModelRegistry.resolveMeta(authID, "qoder/Model 1")
	if !ok || meta.MaxOutputTokens != 4096 {
		t.Fatalf("registry metadata=%+v ok=%v, want MaxOutputTokens=4096", meta, ok)
	}
}

func TestModelRegistryStoresOutputCapPerAuthID(t *testing.T) {
	registry := newModelRegistry()
	registry.storeCatalog(
		"auth-a",
		map[string]string{"qoder/model": "internal-model"},
		map[string]ModelMeta{"qoder/model": {MaxOutputTokens: 4096}},
	)
	registry.storeCatalog(
		"auth-b",
		map[string]string{"qoder/model": "other-model"},
		map[string]ModelMeta{"qoder/model": {MaxOutputTokens: 8192}},
	)

	for authID, want := range map[string]int{"auth-a": 4096, "auth-b": 8192} {
		meta, ok := registry.resolveMeta(authID, "qoder/model")
		if !ok || meta.MaxOutputTokens != want {
			t.Fatalf("auth=%q metadata=%+v ok=%v, want MaxOutputTokens=%d", authID, meta, ok, want)
		}
	}
}

func TestResolvedModelCarriesOutputCap(t *testing.T) {
	registry := newModelRegistry()
	registry.storeCatalog(
		"auth",
		map[string]string{"qoder/model": "internal-model"},
		map[string]ModelMeta{"qoder/model": {MaxOutputTokens: 4096}},
	)
	internalID, meta := registry.resolveModel("auth", "qoder/model")
	resolved := qodertransport.ResolvedModel{InternalID: internalID, MaxOutputTokens: meta.MaxOutputTokens}
	if resolved.MaxOutputTokens != 4096 {
		t.Fatalf("resolved MaxOutputTokens=%d, want 4096", resolved.MaxOutputTokens)
	}
}
