package qodercontrol

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSashControlUsesDesktopIdentity(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for key, want := range map[string]string{
			"Cosy-ClientType": "10", "Cosy-Version": "1.1.107-hotfix.5",
			"Cosy-Scene": "app", "Cosy-Business-Product": "app",
			"Cosy-Data-Policy": "disagree", "User-Agent": "Qoder",
		} {
			if got := r.Header.Get(key); got != want {
				t.Errorf("%s = %q, want %q", key, got, want)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"campaigns":[]}`)
	}))
	defer srv.Close()

	client, err := NewClient(nil, Config{BaseURL: srv.URL, AllowInsecure: true, AllowedHosts: []string{"openapi.qoder.sh"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.FetchCampaigns(context.Background(), g1Credential()); err != nil {
		t.Fatal(err)
	}
}
