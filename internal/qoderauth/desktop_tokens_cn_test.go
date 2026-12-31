package qoderauth

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDesktopCNJobTokenRefusalFallsBackToDevicePair(t *testing.T) {
	resetStore()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/deviceToken/poll":
			_, _ = io.WriteString(w, `{"token":"cn-device","refresh_token":"cn-device-refresh","user_id":"cn-user"}`)
		case "/api/v1/me/jobToken":
			w.WriteHeader(http.StatusForbidden)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	cfg := OAuthConfig{
		BaseURL: srv.URL, APIBaseURL: srv.URL, PollPath: "/api/v1/deviceToken/poll",
		JobTokenPath: "/api/v1/me/jobToken", DeviceTokenFallback: true, ClientID: "cn-client",
	}
	login, err := DeviceLogin(context.Background(), DeviceLoginRequest{Config: cfg, Client: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	status, err := PollLogin(context.Background(), PollLoginRequest{Config: cfg, Client: srv.Client(), TransactionID: login.Transaction.ID})
	if err != nil {
		t.Fatal(err)
	}
	cred := status.Credential
	if cred == nil || !cred.DesktopDeviceChat || cred.AccessToken != "cn-device" || cred.JobToken != "" || cred.DeviceToken != "cn-device" {
		t.Fatalf("CN fallback credential=%+v", cred)
	}
}
