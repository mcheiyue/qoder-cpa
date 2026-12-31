package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/mcheiyue/qoder-cpa/internal/qoderauth"
	"github.com/mcheiyue/qoder-cpa/internal/qodercontrol"
	"github.com/mcheiyue/qoder-cpa/internal/qodertransport/cosy"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

type authService struct {
	oauthConfig     qoderauth.OAuthConfig
	oauthConfigCN   qoderauth.OAuthConfig
	controlConfig   qodercontrol.Config
	controlConfigCN qodercontrol.Config
}

var defaultAuthService = authService{
	oauthConfig: qoderauth.DefaultConfig(), oauthConfigCN: qoderauth.DefaultConfigCN(),
	controlConfig: qodercontrol.DefaultConfig(), controlConfigCN: qodercontrol.DefaultConfigCN(),
}

// regionIsCN reports whether login metadata selects the CN region.
func regionIsCN(md map[string]any) bool {
	v, _ := md["region"].(string)
	return strings.EqualFold(v, "cn")
}

type rpcAuthLoginStartRequest struct {
	pluginapi.AuthLoginStartRequest
	HostCallbackID string `json:"host_callback_id,omitempty"`
}

type rpcAuthLoginPollRequest struct {
	pluginapi.AuthLoginPollRequest
	HostCallbackID string `json:"host_callback_id,omitempty"`
}

type rpcAuthRefreshRequest struct {
	pluginapi.AuthRefreshRequest
	HostCallbackID string `json:"host_callback_id,omitempty"`
}

// refreshLead 是 NextRefreshAfter 相对凭证过期时刻的提前量。
// 宿主 auto_refresh_loop 只在 NextRefreshAfter 到点时才发 refresh，
// 若等于过期时刻则一次失败即 token 已死；ProviderRefreshLead("qoder")
// 返回 nil（宿主只注册了 codex/claude/antigravity/kimi/xai/devin/meta），
// 所以提前量只能由插件给出。
const refreshLead = 5 * time.Minute

// refreshAfterFor 把过期时刻前移 refreshLead，且不早于当前时刻。
// 夹到 now 是为了避免已过期凭证算出「过去很久」的刷新点，那会让宿主立刻重刷并反复失败。
func refreshAfterFor(expiry time.Time) time.Time {
	if expiry.IsZero() {
		return time.Time{}
	}
	next := expiry.Add(-refreshLead)
	if now := time.Now(); next.Before(now) {
		return now
	}
	return next
}

func authData(cred qoderauth.Credential, fileName string) (pluginapi.AuthData, error) {
	if err := cred.Validate(); err != nil {
		return pluginapi.AuthData{}, err
	}
	if !qoderauth.IsValidProfile(cred.Profile) {
		return pluginapi.AuthData{}, fmt.Errorf("invalid transport profile %q", cred.Profile)
	}
	storage, err := json.Marshal(qoderauth.FromCredential(cred))
	if err != nil {
		return pluginapi.AuthData{}, fmt.Errorf("encode auth storage: %w", err)
	}
	id := string(qoderauth.AuthIDForProfile(cred.UserID, cred.Profile))
	label := cred.Email
	if label == "" {
		label = id
	}
	if fileName == "" {
		fileName = id + ".json"
	}
	return pluginapi.AuthData{
		Provider: qoderauth.Provider, ID: id, FileName: fileName, Label: label,
		StorageJSON: storage, Attributes: map[string]string{"transport_profile": string(cred.Profile)},
		NextRefreshAfter: refreshAfterFor(cred.ExpiresAt),
	}, nil
}

func parseStoredCredential(raw []byte) (qoderauth.Credential, error) {
	var storage qoderauth.StorageJSON
	if err := json.Unmarshal(raw, &storage); err != nil {
		return qoderauth.Credential{}, fmt.Errorf("decode qoder auth: %w", err)
	}
	cred := storage.ToCredential()
	if err := cred.Validate(); err != nil {
		return qoderauth.Credential{}, err
	}
	if !qoderauth.IsValidProfile(cred.Profile) {
		return qoderauth.Credential{}, fmt.Errorf("invalid transport profile %q", cred.Profile)
	}
	return cred, nil
}

func (s authService) parse(raw []byte) (pluginapi.AuthParseResponse, error) {
	var req pluginapi.AuthParseRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return pluginapi.AuthParseResponse{}, err
	}
	if req.Provider != "" && !strings.EqualFold(req.Provider, qoderauth.Provider) {
		return pluginapi.AuthParseResponse{}, nil
	}
	cred, err := parseStoredCredential(req.RawJSON)
	if err != nil {
		return pluginapi.AuthParseResponse{}, err
	}
	data, err := authData(cred, req.FileName)
	return pluginapi.AuthParseResponse{Handled: err == nil, Auth: data}, err
}

func (s authService) start(ctx context.Context, raw []byte) (pluginapi.AuthLoginStartResponse, error) {
	var req rpcAuthLoginStartRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return pluginapi.AuthLoginStartResponse{}, err
	}
	client, err := newHostHTTPClient(req.HostCallbackID)
	if err != nil {
		return pluginapi.AuthLoginStartResponse{}, err
	}
	cfg := s.oauthConfig
	region := ""
	if regionIsCN(req.Metadata) {
		cfg = s.oauthConfigCN
		region = "cn"
	}
	login, err := qoderauth.DeviceLogin(ctx, qoderauth.DeviceLoginRequest{Config: cfg, Client: client})
	if err != nil {
		return pluginapi.AuthLoginStartResponse{}, err
	}
	resp := pluginapi.AuthLoginStartResponse{
		Provider: qoderauth.Provider, URL: login.VerifyURL,
		State: string(login.Transaction.ID), ExpiresAt: login.ExpiresAt,
	}
	// 回填 region：宿主把它存入 OAuth session，poll 时原样带回，保证轮询与 start 同域。
	if region != "" {
		resp.Metadata = map[string]any{"region": region}
	}
	return resp, nil
}

func (s authService) poll(ctx context.Context, raw []byte) (pluginapi.AuthLoginPollResponse, error) {
	var req rpcAuthLoginPollRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return pluginapi.AuthLoginPollResponse{}, err
	}
	client, err := newHostHTTPClient(req.HostCallbackID)
	if err != nil {
		return pluginapi.AuthLoginPollResponse{}, err
	}
	oauthCfg, controlCfg := s.oauthConfig, s.controlConfig
	if regionIsCN(req.Metadata) {
		oauthCfg, controlCfg = s.oauthConfigCN, s.controlConfigCN
	}
	status, err := qoderauth.PollLogin(ctx, qoderauth.PollLoginRequest{
		Config: oauthCfg, Client: client, TransactionID: qoderauth.TransactionID(req.State),
	})
	if err != nil {
		return pluginapi.AuthLoginPollResponse{}, err
	}
	if status.Status == qoderauth.TransactionPending {
		return pluginapi.AuthLoginPollResponse{Status: pluginapi.AuthLoginStatusPending, Message: status.Message}, nil
	}
	control, err := qodercontrol.NewClient(client, controlCfg)
	if err != nil {
		return pluginapi.AuthLoginPollResponse{}, err
	}
	profileCredential := *status.Credential
	if status.Credential.DeviceToken != "" {
		profileCredential.AccessToken = status.Credential.DeviceToken
	}
	profile, err := control.FetchProfile(ctx, profileCredential)
	if err != nil && status.Credential.UserID == "" {
		return pluginapi.AuthLoginPollResponse{}, err
	}
	if profile != nil {
		status.Credential.UserID = profile.UserID
		status.Credential.Email = profile.Email
		status.Credential.OrganizationID = profile.OrganizationID
		status.Credential.OrganizationTags = append([]string(nil), profile.OrganizationTags...)
	}
	if regionIsCN(req.Metadata) {
		status.Credential.Profile = qoderauth.TransportProfileCosyCN
	} else {
		status.Credential.Profile = qoderauth.TransportProfileCosyAPI2
	}
	runtime, err := cosy.DeriveRuntimeFields(rand.Reader, cosy.RuntimeFieldInput{
		UID: status.Credential.UserID, OrganizationID: status.Credential.OrganizationID,
		OrganizationTags: status.Credential.OrganizationTags, DataPolicyAgreed: true,
		SecurityOAuthToken: status.Credential.AccessToken,
	})
	if err != nil {
		return pluginapi.AuthLoginPollResponse{}, err
	}
	status.Credential.RuntimeInfo = runtime.EncryptUserInfo
	status.Credential.RuntimeKey = runtime.Key
	data, err := authData(*status.Credential, "")
	if err != nil {
		return pluginapi.AuthLoginPollResponse{}, err
	}
	return pluginapi.AuthLoginPollResponse{Status: pluginapi.AuthLoginStatusSuccess, Auth: data}, nil
}

type rpcAuthPATRequest struct {
	Provider       string `json:"provider,omitempty"`
	PAT            string `json:"pat"`
	Region         string `json:"region,omitempty"`
	HostCallbackID string `json:"host_callback_id,omitempty"`
}

func (s authService) pat(ctx context.Context, raw []byte) (pluginapi.AuthLoginPollResponse, error) {
	var req rpcAuthPATRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return pluginapi.AuthLoginPollResponse{}, err
	}
	if req.Provider != "" && !strings.EqualFold(req.Provider, qoderauth.Provider) {
		return pluginapi.AuthLoginPollResponse{}, fmt.Errorf("unsupported auth provider %q", req.Provider)
	}
	client, err := newHostHTTPClient(req.HostCallbackID)
	if err != nil {
		return pluginapi.AuthLoginPollResponse{}, err
	}
	cfg := s.oauthConfig
	profile := qoderauth.TransportProfileCosyAPI2
	if strings.EqualFold(req.Region, "cn") {
		cfg = s.oauthConfigCN
		profile = qoderauth.TransportProfileCosyCN
	}
	exchanged, err := qoderauth.ExchangePAT(ctx, qoderauth.PATExchangeRequest{Config: cfg, Client: client, PAT: req.PAT})
	if err != nil {
		return pluginapi.AuthLoginPollResponse{}, err
	}
	exchanged.Credential.Profile = profile
	runtime, err := cosy.DeriveRuntimeFields(rand.Reader, cosy.RuntimeFieldInput{
		UID: exchanged.Credential.UserID, DataPolicyAgreed: true,
		SecurityOAuthToken: exchanged.Credential.AccessToken,
	})
	if err != nil {
		return pluginapi.AuthLoginPollResponse{}, err
	}
	exchanged.Credential.RuntimeInfo = runtime.EncryptUserInfo
	exchanged.Credential.RuntimeKey = runtime.Key
	data, err := authData(exchanged.Credential, "")
	if err != nil {
		return pluginapi.AuthLoginPollResponse{}, err
	}
	return pluginapi.AuthLoginPollResponse{Status: pluginapi.AuthLoginStatusSuccess, Auth: data}, nil
}

func (s authService) refresh(ctx context.Context, raw []byte) (pluginapi.AuthRefreshResponse, error) {
	var req rpcAuthRefreshRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return pluginapi.AuthRefreshResponse{}, err
	}
	cred, err := parseStoredCredential(req.StorageJSON)
	if err != nil {
		return pluginapi.AuthRefreshResponse{}, err
	}
	client, err := newHostHTTPClient(req.HostCallbackID)
	if err != nil {
		return pluginapi.AuthRefreshResponse{}, err
	}
	refreshCfg := s.oauthConfig
	if cred.Profile == qoderauth.TransportProfileCosyCN {
		refreshCfg = s.oauthConfigCN
	}
	tokenKind := "legacy"
	refreshPath := refreshCfg.DeviceRefreshPath
	if cred.JobToken != "" && !cred.DesktopDeviceChat {
		tokenKind = "job"
		refreshPath = refreshCfg.JobTokenRefreshPath
	} else if cred.DeviceToken != "" {
		tokenKind = "device"
	}
	if refreshPath == "" {
		if tokenKind == "job" {
			refreshPath = "/api/v1/jobToken/refresh"
		} else {
			refreshPath = "/api/v1/deviceToken/refresh"
		}
	}
	refreshed, err := qoderauth.Refresh(ctx, qoderauth.RefreshRequest{
		Config: qoderauth.RefreshConfig{TokenURL: strings.TrimRight(refreshCfg.APIBaseURL, "/") + refreshPath, ClientID: refreshCfg.ClientID, TokenKind: tokenKind},
		Client: client, Cred: cred,
	})
	if err != nil {
		return pluginapi.AuthRefreshResponse{}, err
	}
	if refreshed.Credential.JobToken != "" || refreshed.Credential.DeviceToken != "" {
		runtime, runtimeErr := cosy.DeriveRuntimeFields(rand.Reader, cosy.RuntimeFieldInput{
			UID: refreshed.Credential.UserID, OrganizationID: refreshed.Credential.OrganizationID,
			OrganizationTags: refreshed.Credential.OrganizationTags, DataPolicyAgreed: true,
			SecurityOAuthToken: refreshed.Credential.AccessToken,
		})
		if runtimeErr != nil {
			return pluginapi.AuthRefreshResponse{}, runtimeErr
		}
		refreshed.Credential.RuntimeInfo = runtime.EncryptUserInfo
		refreshed.Credential.RuntimeKey = runtime.Key
	}
	data, err := authData(refreshed.Credential, "")
	if err != nil {
		return pluginapi.AuthRefreshResponse{}, err
	}
	return pluginapi.AuthRefreshResponse{Auth: data, NextRefreshAfter: refreshed.NextRefreshAfter}, nil
}
