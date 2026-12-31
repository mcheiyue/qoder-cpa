package qodercontrol

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"testing"

	"github.com/mcheiyue/qoder-cpa/internal/qoderauth"
	"github.com/mcheiyue/qoder-cpa/internal/qodertransport/cosy"
)

type desktopModelRoundTripper struct {
	request *http.Request
	body    []byte
}

func (rt *desktopModelRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	rt.request = req.Clone(req.Context())
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(bytes.NewReader(rt.body)),
		Header:     http.Header{"Content-Type": {"application/json"}},
	}, nil
}

func TestFetchSignedModelsDesktopRequestAndDecode(t *testing.T) {
	fixture := []byte(`{"data":[{"key":"qfmodel","name":"Qwen Flash"}]}`)
	rt := &desktopModelRoundTripper{body: cosy.EncodeBody(fixture)}
	client, err := NewClient(&http.Client{Transport: rt}, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	models, err := client.FetchModels(context.Background(), qoderauth.Credential{
		AccessToken: "at", UserID: "user-1", MachineID: "machine-1",
		RuntimeInfo: "runtime-info", RuntimeKey: "runtime-key",
		Profile: qoderauth.TransportProfileCosyAPI2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0].ID != "qfmodel" {
		t.Fatalf("models = %#v, want decoded fixture", models)
	}
	if got := rt.request.URL.Query().Get("Encode"); got != "1" {
		t.Fatalf("Encode = %q, want 1", got)
	}
	for key, want := range map[string]string{
		"Cosy-ClientType": "10", "Cosy-Version": "1.1.107-hotfix.5",
		"Cosy-Scene": "app", "Cosy-Business-Product": "app",
		"Cosy-Data-Policy": "disagree", "Cosy-MachineId": "machine-1",
		"Cosy-MachineToken": "machine-1", "Cosy-MachineType": "5",
		"Cosy-MachineOS": "x86_64_win32", "Accept-Encoding": "identity",
	} {
		if got := rt.request.Header.Get(key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	if _, present := rt.request.Header["Cosy-Machinehostname"]; !present {
		t.Fatal("Cosy-MachineHostname header must be present; runtime hostname is intentionally unavailable")
	}
	if rt.request.Header.Get("User-Agent") != "" {
		t.Fatalf("model-list User-Agent = %q, want unset (Go transport default is separate)", rt.request.Header.Get("User-Agent"))
	}
}
