package qoderauth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// PATExchangeRequest contains the endpoint and Personal Access Token used to
// obtain a Qoder job token.
type PATExchangeRequest struct {
	Config OAuthConfig
	Client *http.Client
	PAT    string
}

// PATExchangeResponse is the credential produced by a successful PAT exchange.
type PATExchangeResponse struct {
	Credential Credential
}

type patExchangeResponse struct {
	Token        string `json:"token"`
	DeviceToken  string `json:"device_token"`
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	RefreshAlt   string `json:"refreshToken"`
	ExpiresIn    int64  `json:"expires_in"`
	ExpireTime   any    `json:"expire_time"`
	ExpiresAt    any    `json:"expires_at"`
}

// ExchangePAT trades a Personal Access Token for a job token and enriches its
// identity from /api/v1/userinfo. PATs never become device tokens.
func ExchangePAT(ctx context.Context, req PATExchangeRequest) (*PATExchangeResponse, error) {
	pat := strings.TrimSpace(req.PAT)
	if pat == "" {
		return nil, errors.New("qoderauth: PAT is required")
	}
	if !strings.HasPrefix(pat, "pt-") {
		return nil, errors.New("qoderauth: PAT must start with pt-")
	}
	if req.Client == nil {
		return nil, errors.New("qoderauth: nil HTTP client")
	}
	base := strings.TrimRight(req.Config.APIBaseURL, "/")
	if base == "" {
		return nil, errors.New("qoderauth: empty API base URL")
	}

	body, err := json.Marshal(map[string]string{"personal_token": pat})
	if err != nil {
		return nil, fmt.Errorf("qoderauth: encoding PAT exchange request: %w", err)
	}
	exchangeURL := base + "/api/v1/jobToken/exchange"
	exchangeReq, err := http.NewRequestWithContext(ctx, http.MethodPost, exchangeURL, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("qoderauth: building PAT exchange request: %w", err)
	}
	exchangeReq.Header.Set("Accept", "application/json")
	exchangeReq.Header.Set("Content-Type", "application/json")
	exchangeResp, err := req.Client.Do(exchangeReq)
	if err != nil {
		return nil, fmt.Errorf("qoderauth: PAT exchange failed: %w", err)
	}
	exchangeBody, readErr := readResponse(exchangeResp)
	if readErr != nil {
		return nil, readErr
	}
	if exchangeResp.StatusCode == http.StatusBadRequest || exchangeResp.StatusCode == http.StatusUnauthorized || exchangeResp.StatusCode == http.StatusForbidden {
		return nil, fmt.Errorf("qoderauth: PAT exchange refused (HTTP %d)", exchangeResp.StatusCode)
	}
	if exchangeResp.StatusCode < 200 || exchangeResp.StatusCode >= 300 {
		return nil, fmt.Errorf("qoderauth: PAT exchange failed (HTTP %d)", exchangeResp.StatusCode)
	}

	var token patExchangeResponse
	if err := json.Unmarshal(exchangeBody, &token); err != nil {
		return nil, fmt.Errorf("qoderauth: malformed PAT exchange response: %w", err)
	}
	access := strings.TrimSpace(token.Token)
	if access == "" {
		access = strings.TrimSpace(token.DeviceToken)
	}
	if access == "" {
		access = strings.TrimSpace(token.AccessToken)
	}
	if access == "" {
		return nil, errors.New("qoderauth: PAT exchange returned no job token")
	}
	refresh := strings.TrimSpace(token.RefreshToken)
	if refresh == "" {
		refresh = strings.TrimSpace(token.RefreshAlt)
	}

	userinfoReq, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v1/userinfo", nil)
	if err != nil {
		return nil, fmt.Errorf("qoderauth: building userinfo request: %w", err)
	}
	userinfoReq.Header.Set("Accept", "application/json")
	userinfoReq.Header.Set("Authorization", "Bearer "+access)
	userinfoResp, err := req.Client.Do(userinfoReq)
	if err != nil {
		return nil, fmt.Errorf("qoderauth: userinfo request failed: %w", err)
	}
	userinfoBody, readErr := readResponse(userinfoResp)
	if readErr != nil {
		return nil, readErr
	}
	if userinfoResp.StatusCode < 200 || userinfoResp.StatusCode >= 300 {
		return nil, fmt.Errorf("qoderauth: userinfo request failed (HTTP %d)", userinfoResp.StatusCode)
	}
	machineID, err := newMachineID()
	if err != nil {
		return nil, err
	}
	var user struct {
		ID     string `json:"id"`
		UserID string `json:"user_id"`
		UID    string `json:"uid"`
		Email  string `json:"email"`
		Name   string `json:"name"`
	}
	if err := json.Unmarshal(userinfoBody, &user); err != nil {
		return nil, fmt.Errorf("qoderauth: malformed userinfo response: %w", err)
	}
	uid := strings.TrimSpace(user.ID)
	if uid == "" {
		uid = strings.TrimSpace(user.UserID)
	}
	if uid == "" {
		uid = strings.TrimSpace(user.UID)
	}
	if uid == "" {
		return nil, errors.New("qoderauth: PAT userinfo returned no user id")
	}

	return &PATExchangeResponse{Credential: Credential{
		AccessToken: access, RefreshToken: refresh, ExpiresAt: patExpiry(token), UserID: uid,
		MachineID: machineID, Email: strings.TrimSpace(user.Email), PAT: pat,
		JobToken: access, JobRefreshToken: refresh,
	}}, nil
}

func patExpiry(resp patExchangeResponse) time.Time {
	for _, value := range []any{resp.ExpireTime, resp.ExpiresAt} {
		if at := parsePATTime(value); !at.IsZero() && at.After(time.Now()) {
			return at
		}
	}
	if resp.ExpiresIn > 0 {
		return time.Now().Add(time.Duration(resp.ExpiresIn) * time.Millisecond)
	}
	return time.Now().Add(24 * time.Hour)
}

func parsePATTime(value any) time.Time {
	switch v := value.(type) {
	case float64:
		return epochTime(v)
	case int64:
		return epochTime(float64(v))
	case string:
		if n, err := time.Parse(time.RFC3339, strings.TrimSpace(v)); err == nil {
			return n
		}
		if n, err := json.Number(v).Float64(); err == nil {
			return epochTime(n)
		}
	}
	return time.Time{}
}

func epochTime(value float64) time.Time {
	if value <= 0 {
		return time.Time{}
	}
	if value < 1e12 {
		value *= 1000
	}
	return time.UnixMilli(int64(value))
}

func readResponse(resp *http.Response) ([]byte, error) {
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("qoderauth: reading upstream response: %w", err)
	}
	if len(body) > maxResponseBodyBytes {
		return nil, ErrResponseTooLarge
	}
	return body, nil
}
