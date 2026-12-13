package cosy

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTransport_HTTPErrorClassifiesKnownQuotaMessages(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   SecurityCategory
	}{
		{"nested string code", http.StatusUnauthorized, `{"error":{"code":"10010","message":"Daily allowance exhausted"}}`, CatRateLimited},
		{"top-level integer code", http.StatusForbidden, `{"code":10011,"message":"user quota exhausted"}`, CatRateLimited},
		{"plain text body", http.StatusForbidden, "billing daily count exceeded", CatRateLimited},
		{"authentication code has priority", http.StatusUnauthorized, `{"code":105,"message":"user quota exhausted"}`, CatAuthFailure},
		{"other business code is unchanged", http.StatusForbidden, `{"code":110,"message":"user quota exhausted"}`, CatForbidden},
		{"unrelated forbidden error", http.StatusForbidden, `{"message":"model access denied"}`, CatForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Retry-After", "17")
				w.WriteHeader(tt.status)
				_, _ = fmt.Fprint(w, tt.body)
			}))
			defer ts.Close()

			tr, err := NewTransport(Config{
				HTTPClient:        ts.Client(),
				Endpoint:          EndpointAPI2,
				BaseURL:           ts.URL,
				AllowTestEndpoint: true,
			})
			if err != nil {
				t.Fatalf("NewTransport: %v", err)
			}
			_, err = tr.Stream(context.Background(), StreamRequest{
				RuntimeFields: deriveTestFields(t),
				RequestBody:   []byte(`{}`),
				RequestID:     "r",
				CosyVersion:   "1.1.34",
			})
			var httpErr *HTTPError
			if !errors.As(err, &httpErr) {
				t.Fatalf("not HTTPError: %v", err)
			}
			if httpErr.Category() != tt.want {
				t.Errorf("category: got %q, want %q", httpErr.Category(), tt.want)
			}
			if httpErr.RetryAfterSec != 17 {
				t.Errorf("RetryAfterSec: got %d, want 17", httpErr.RetryAfterSec)
			}
		})
	}
}
