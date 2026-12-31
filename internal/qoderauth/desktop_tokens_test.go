package qoderauth

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func TestDesktopDeviceLoginAndPollExchangeSeparatePairs(t *testing.T) {
	resetStore()
	const clientID = "desktop-client"
	var jobBody map[string]string
	var jobAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/device/selectAccounts":
			if got := r.URL.Query().Get("client_id"); got != clientID {
				t.Errorf("device client_id=%q, want %q", got, clientID)
			}
			w.WriteHeader(http.StatusOK)
		case "/api/v1/deviceToken/poll":
			_, _ = io.WriteString(w, `{"token":"device-token","refresh_token":"device-refresh","user_id":"user-1"}`)
		case "/api/v1/me/jobToken":
			jobAuth = r.Header.Get("Authorization")
			if err := json.NewDecoder(r.Body).Decode(&jobBody); err != nil {
				t.Errorf("decode job body: %v", err)
			}
			_, _ = io.WriteString(w, `{"token":"job-token","refresh_token":"job-refresh","expires_in":3600000}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := OAuthConfig{
		BaseURL: srv.URL, APIBaseURL: srv.URL, DevicePath: "/device/selectAccounts",
		PollPath: "/api/v1/deviceToken/poll", JobTokenPath: "/api/v1/me/jobToken",
		ClientID: clientID,
	}
	login, err := DeviceLogin(context.Background(), DeviceLoginRequest{Config: cfg, Client: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	loginURL, err := url.Parse(login.VerifyURL)
	if err != nil || loginURL.Query().Get("client_id") != clientID {
		t.Fatalf("device URL=%q, client_id=%q", login.VerifyURL, loginURL.Query().Get("client_id"))
	}
	status, err := PollLogin(context.Background(), PollLoginRequest{Config: cfg, Client: srv.Client(), TransactionID: login.Transaction.ID})
	if err != nil {
		t.Fatal(err)
	}
	if status.Credential == nil {
		t.Fatal("missing credential")
	}
	cred := status.Credential
	if jobAuth != "Bearer device-token" {
		t.Fatalf("job Authorization=%q, want device token", jobAuth)
	}
	if jobBody["clientId"] != clientID {
		t.Fatalf("job body=%v, want clientId=%q", jobBody, clientID)
	}
	if cred.AccessToken != "job-token" || cred.RefreshToken != "job-refresh" {
		t.Fatalf("active pair=%q/%q, want job pair", cred.AccessToken, cred.RefreshToken)
	}
	if cred.DeviceToken != "device-token" || cred.DeviceRefreshToken != "device-refresh" {
		t.Fatalf("device pair=%q/%q", cred.DeviceToken, cred.DeviceRefreshToken)
	}
	if cred.JobToken != "job-token" || cred.JobRefreshToken != "job-refresh" {
		t.Fatalf("job pair=%q/%q", cred.JobToken, cred.JobRefreshToken)
	}
	if cred.DesktopDeviceChat {
		t.Fatal("international job-token account must not be deviceChat")
	}
}

func TestDesktopRefreshRoutesJobAndDevicePairs(t *testing.T) {
	calls := make([]string, 0, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		calls = append(calls, r.URL.Path+" "+body["refresh_token"])
		if r.URL.Path == "/api/v1/jobToken/refresh" {
			_, _ = io.WriteString(w, `{"token":"job-2","refresh_token":"job-refresh-2","expires_in":3600}`)
			return
		}
		_, _ = io.WriteString(w, `{"device_token":"device-2","refresh_token":"device-refresh-2","expires_at":"2030-01-01T00:00:00Z"}`)
	}))
	defer srv.Close()

	job, err := Refresh(context.Background(), RefreshRequest{
		Config: RefreshConfig{TokenURL: srv.URL + "/api/v1/jobToken/refresh", ClientID: "desktop-client", TokenKind: "job"},
		Client: srv.Client(), Cred: Credential{AccessToken: "job-1", RefreshToken: "job-refresh-1", JobToken: "job-1", JobRefreshToken: "job-refresh-1", DeviceToken: "device-1", DeviceRefreshToken: "device-refresh-1", UserID: "u1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if job.Credential.JobToken != "job-2" || job.Credential.JobRefreshToken != "job-refresh-2" || job.Credential.DeviceToken != "device-1" {
		t.Fatalf("job refresh credential=%+v", job.Credential)
	}
	device, err := Refresh(context.Background(), RefreshRequest{
		Config: RefreshConfig{TokenURL: srv.URL + "/api/v1/deviceToken/refresh", ClientID: "desktop-client", TokenKind: "device"},
		Client: srv.Client(), Cred: Credential{AccessToken: "device-1", RefreshToken: "device-refresh-1", DeviceToken: "device-1", DeviceRefreshToken: "device-refresh-1", JobToken: "job-1", JobRefreshToken: "job-refresh-1", UserID: "u1", DesktopDeviceChat: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if device.Credential.DeviceToken != "device-2" || device.Credential.DeviceRefreshToken != "device-refresh-2" || device.Credential.JobToken != "job-1" {
		t.Fatalf("device refresh credential=%+v", device.Credential)
	}
	if len(calls) != 2 || calls[0] != "/api/v1/jobToken/refresh job-refresh-1" || calls[1] != "/api/v1/deviceToken/refresh device-refresh-1" {
		t.Fatalf("refresh calls=%v", calls)
	}
}

func TestDesktopStorageRoundTripKeepsPATAndBothPairs(t *testing.T) {
	cred := Credential{
		AccessToken: "job", RefreshToken: "job-refresh", PAT: "pat",
		ExpiresAt: time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC), UserID: "u1",
		JobToken: "job", JobRefreshToken: "job-refresh", DeviceToken: "device", DeviceRefreshToken: "device-refresh",
		DesktopDeviceChat: true, MachineID: "machine", Profile: TransportProfileCosyCN,
	}
	back := FromCredential(cred).ToCredential()
	if back.AccessToken != cred.AccessToken || back.RefreshToken != cred.RefreshToken || back.PAT != cred.PAT ||
		back.JobToken != cred.JobToken || back.JobRefreshToken != cred.JobRefreshToken ||
		back.DeviceToken != cred.DeviceToken || back.DeviceRefreshToken != cred.DeviceRefreshToken ||
		back.DesktopDeviceChat != cred.DesktopDeviceChat {
		t.Fatalf("round trip changed token pairs: %+v", back)
	}
}
