package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mcheiyue/qoder-cpa/internal/qoderauth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestPATLoginPersistsPATWithoutDeviceToken(t *testing.T) {
	previous := defaultAuthService
	previousHost := hostJSONCall
	t.Cleanup(func() { defaultAuthService, hostJSONCall = previous, previousHost })
	defaultAuthService = authService{
		oauthConfig:   qoderauth.OAuthConfig{APIBaseURL: "https://qoder.test", ClientID: "client"},
		oauthConfigCN: qoderauth.DefaultConfigCN(),
	}
	hostJSONCall = patHost(t, map[string]int{})

	raw, err := json.Marshal(map[string]any{"provider": "qoder", "pat": "pt-secret", "host_callback_id": "cb-pat"})
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := handleMethod("auth.pat", raw)
	if err != nil {
		t.Fatal(err)
	}
	result := decodeResult[pluginapi.AuthLoginPollResponse](t, envelope)
	if result.Status != pluginapi.AuthLoginStatusSuccess {
		t.Fatalf("status=%q", result.Status)
	}
	cred, err := parseStoredCredential(result.Auth.StorageJSON)
	if err != nil {
		t.Fatal(err)
	}
	if cred.PAT != "pt-secret" || cred.AccessToken != "job-token" || cred.UserID != "user-1" {
		t.Fatalf("credential=%+v", cred)
	}
	if cred.MachineID == "" || cred.RuntimeInfo == "" || cred.RuntimeKey == "" {
		t.Fatalf("runtime credential=%+v", cred)
	}
	if strings.Contains(string(result.Auth.StorageJSON), `"device_token"`) || strings.Contains(string(result.Auth.StorageJSON), `"device_refresh"`) {
		t.Fatalf("device token persisted: %s", result.Auth.StorageJSON)
	}
}

func TestPATRefreshReExchangesWhenJobRefreshIsInvalid(t *testing.T) {
	previous := defaultAuthService
	previousHost := hostJSONCall
	t.Cleanup(func() { defaultAuthService, hostJSONCall = previous, previousHost })
	defaultAuthService = authService{oauthConfig: qoderauth.OAuthConfig{APIBaseURL: "https://qoder.test", ClientID: "client"}}
	calls := map[string]int{}
	hostJSONCall = patHost(t, calls)
	old := qoderauth.Credential{
		AccessToken: "old-job", RefreshToken: "old-refresh", PAT: "pt-reexchange", ExpiresAt: time.Now().Add(-time.Minute),
		UserID: "user-1", Email: "u@example.com", MachineID: "m-old",
		RuntimeInfo: "runtime-info", RuntimeKey: "runtime-key", Profile: qoderauth.TransportProfileCosyAPI2,
	}
	data, err := authData(old, "")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(rpcAuthRefreshRequest{AuthRefreshRequest: pluginapi.AuthRefreshRequest{
		AuthID: data.ID, AuthProvider: qoderauth.Provider, StorageJSON: data.StorageJSON,
	}, HostCallbackID: "cb-refresh"})
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := handleMethod(pluginabi.MethodAuthRefresh, raw)
	if err != nil {
		t.Fatal(err)
	}
	result := decodeResult[pluginapi.AuthRefreshResponse](t, envelope)
	cred, err := parseStoredCredential(result.Auth.StorageJSON)
	if err != nil {
		t.Fatal(err)
	}
	if cred.AccessToken != "job-token" || cred.PAT != "pt-reexchange" || cred.UserID != "user-1" {
		t.Fatalf("credential=%+v", cred)
	}
	if calls["/api/v1/deviceToken/refresh"] != 1 || calls["/api/v1/jobToken/exchange"] != 1 {
		t.Fatalf("calls=%v", calls)
	}
}

func TestManagementPATRouteTriggersSaveWithoutReturningPAT(t *testing.T) {
	previous := defaultManagementService
	previousAuth := defaultAuthService
	previousHost := hostJSONCall
	t.Cleanup(func() {
		defaultManagementService, defaultAuthService, hostJSONCall = previous, previousAuth, previousHost
	})
	defaultAuthService = authService{oauthConfig: qoderauth.OAuthConfig{APIBaseURL: "https://qoder.test", ClientID: "client"}}
	var saved pluginapi.HostAuthSaveRequest
	hostJSONCall = patHost(t, map[string]int{})
	defaultManagementService = &managementService{hostCall: func(method string, payload any) (json.RawMessage, error) {
		if method != pluginabi.MethodHostAuthSave {
			t.Fatalf("method=%q payload=%v", method, payload)
		}
		saved = payload.(pluginapi.HostAuthSaveRequest)
		return json.RawMessage(`{}`), nil
	}}
	raw, err := json.Marshal(pluginapi.ManagementRequest{
		Method: http.MethodPost, Path: "/v0/management/qoder/accounts/pat",
		Body: []byte(`{"pat":"pt-management","host_callback_id":"cb-management","name":"qoder-pat.json"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	response, err := handleMethod(pluginabi.MethodManagementHandle, raw)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(response), "pt-management") || !strings.Contains(string(saved.JSON), `"pat":"pt-management"`) {
		t.Fatalf("response=%s saved=%s", response, saved.JSON)
	}
}

func patHost(t *testing.T, calls map[string]int) func(string, any) (json.RawMessage, error) {
	t.Helper()
	return func(method string, payload any) (json.RawMessage, error) {
		if method != pluginabi.MethodHostHTTPDo {
			t.Fatalf("method=%q", method)
		}
		req := payload.(map[string]any)["request"].(pluginapi.HTTPRequest)
		u, err := url.Parse(req.URL)
		if err != nil {
			t.Fatal(err)
		}
		calls[u.Path]++
		status := http.StatusOK
		body := `{"token":"job-token","refresh_token":"job-refresh","expires_in":86400000}`
		switch u.Path {
		case "/api/v1/deviceToken/refresh":
			status = http.StatusUnauthorized
			body = `{"error":"expired_token"}`
		case "/api/v1/userinfo":
			body = `{"id":"user-1","email":"u@example.com","name":"User"}`
		case "/api/v1/jobToken/exchange":
			var exchange map[string]string
			if err := json.Unmarshal(req.Body, &exchange); err != nil || exchange["personal_token"] == "" {
				t.Fatalf("exchange body=%s err=%v", req.Body, err)
			}
		default:
			t.Fatalf("unexpected URL=%s", req.URL)
		}
		return json.Marshal(pluginapi.HTTPResponse{StatusCode: status, Headers: http.Header{"Content-Type": {"application/json"}}, Body: []byte(body)})
	}
}
