package qoderauth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestExchangePATUsesJobTokenAndUserinfoContract(t *testing.T) {
	var exchangeBody map[string]string
	var userinfoAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/jobToken/exchange":
			if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
				t.Fatalf("exchange request=%s content-type=%q", r.Method, r.Header.Get("Content-Type"))
			}
			if err := json.NewDecoder(r.Body).Decode(&exchangeBody); err != nil {
				t.Fatal(err)
			}
			_, _ = w.Write([]byte(`{"token":"job-token","refresh_token":"job-refresh","expires_in":86400000}`))
		case "/api/v1/userinfo":
			userinfoAuth = r.Header.Get("Authorization")
			_, _ = w.Write([]byte(`{"id":"user-1","email":"u@example.com","name":"User"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	got, err := ExchangePAT(context.Background(), PATExchangeRequest{
		Config: OAuthConfig{APIBaseURL: srv.URL}, Client: srv.Client(), PAT: "pt-secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	if exchangeBody["personal_token"] != "pt-secret" {
		t.Fatalf("exchange body=%v", exchangeBody)
	}
	if got.Credential.AccessToken != "job-token" || got.Credential.RefreshToken != "job-refresh" {
		t.Fatalf("credential=%+v", got.Credential)
	}
	if got.Credential.UserID != "user-1" || got.Credential.Email != "u@example.com" || got.Credential.PAT != "pt-secret" {
		t.Fatalf("identity=%+v", got.Credential)
	}
	if userinfoAuth != "Bearer job-token" {
		t.Fatalf("userinfo authorization=%q", userinfoAuth)
	}
	if !got.Credential.ExpiresAt.After(time.Now()) {
		t.Fatalf("expiry=%v", got.Credential.ExpiresAt)
	}
}

func TestExchangePATAcceptsAlternateTokenFields(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/jobToken/exchange" {
			_, _ = w.Write([]byte(`{"access_token":"job-alt","refreshToken":"refresh-alt","expire_time":"2030-01-01T00:00:00Z"}`))
			return
		}
		_, _ = w.Write([]byte(`{"uid":"user-alt"}`))
	}))
	defer srv.Close()

	got, err := ExchangePAT(context.Background(), PATExchangeRequest{Config: OAuthConfig{APIBaseURL: srv.URL}, Client: srv.Client(), PAT: "pt-alt"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Credential.AccessToken != "job-alt" || got.Credential.RefreshToken != "refresh-alt" {
		t.Fatalf("credential=%+v", got.Credential)
	}
}

func TestExchangePATRejectsWithoutUserIDOrPAT(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"token":"job-token"}`))
	}))
	defer srv.Close()

	_, err := ExchangePAT(context.Background(), PATExchangeRequest{Config: OAuthConfig{APIBaseURL: srv.URL}, Client: srv.Client(), PAT: ""})
	if err == nil || !strings.Contains(err.Error(), "PAT is required") {
		t.Fatalf("err=%v", err)
	}
	_, err = ExchangePAT(context.Background(), PATExchangeRequest{Config: OAuthConfig{APIBaseURL: srv.URL}, Client: srv.Client(), PAT: "not-a-pt-token"})
	if err == nil || !strings.Contains(err.Error(), "PAT must start with pt-") {
		t.Fatalf("err=%v, want pt- prefix rejection", err)
	}
	_, err = ExchangePAT(context.Background(), PATExchangeRequest{Config: OAuthConfig{APIBaseURL: srv.URL}, Client: srv.Client(), PAT: "pt-no-id"})
	if err == nil || !strings.Contains(err.Error(), "user id") {
		t.Fatalf("err=%v", err)
	}
}

func TestOAuthRefresh401WithoutPATDoesNotExchange(t *testing.T) {
	exchanges := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/deviceToken/refresh":
			w.WriteHeader(http.StatusUnauthorized)
		case "/api/v1/jobToken/exchange":
			exchanges++
			_, _ = w.Write([]byte(`{"token":"unexpected"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	_, err := Refresh(context.Background(), RefreshRequest{
		Config: RefreshConfig{TokenURL: srv.URL + "/api/v1/deviceToken/refresh", ClientID: "client"},
		Client: srv.Client(), Cred: Credential{AccessToken: "old", RefreshToken: "refresh", UserID: "user-1"},
	})
	if err == nil || !errors.Is(err, ErrUpstreamFailed) {
		t.Fatalf("err=%v", err)
	}
	if exchanges != 0 {
		t.Fatalf("OAuth refresh without PAT exchanged %d times", exchanges)
	}
}

func TestRefreshErrorScrubsPAT(t *testing.T) {
	pat := "pt-sensitive-123"
	message := scrubSecrets("refresh failed for "+pat, Credential{PAT: pat})
	if strings.Contains(message, pat) || !strings.Contains(message, "***") {
		t.Fatalf("message=%q", message)
	}
}
