package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mcheiyue/qoder-cpa/internal/qoderauth"
	"github.com/mcheiyue/qoder-cpa/internal/qodercontrol"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

type managementService struct {
	mu                  sync.Mutex
	hostCall            func(string, any) (json.RawMessage, error)
	fetchQuota          func(context.Context, qoderauth.Credential) (*qodercontrol.Quota, error)
	fetchModels         func(context.Context, qoderauth.Credential) ([]qodercontrol.Model, error)
	fetchCampaigns      func(context.Context, qoderauth.Credential) (*qodercontrol.CampaignsResult, error)
	doClaimCampaign     func(context.Context, qoderauth.Credential, qodercontrol.Campaign) (*qodercontrol.ClaimResult, error)
	fetchCreditsSummary func(context.Context, qoderauth.Credential) (*qodercontrol.CreditsSummary, error)
	fetchSeatActivity   func(context.Context, qoderauth.Credential) (*qodercontrol.SeatActivity, error)
}

var defaultManagementService = &managementService{
	hostCall: callHostJSON, fetchQuota: fetchManagementQuota, fetchModels: fetchManagementModels,
	fetchCampaigns: fetchManagementCampaigns, doClaimCampaign: claimManagementCampaign,
	fetchCreditsSummary: fetchManagementCreditsSummary, fetchSeatActivity: fetchManagementSeatActivity,
}

type managementHandler struct {
	kind string
}

type managementAccountsResponse struct {
	Accounts []managementAccount `json:"accounts"`
}

type managementModelsResponse struct {
	Models []managementModel `json:"models"`
}

type managementModel struct {
	AuthIndex   string `json:"auth_index"`
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	// Profile 是产出该行的凭证 transport profile。国际站与 CN 站对同一模型可能给出
	// 不同倍率，去重必须按 profile 分区，否则先遍历的账号会独占该行并静默丢弃另一站的值。
	Profile string `json:"profile,omitempty"`
	// Rate 是上游倍率，0 是免费档的有效取值，故不带 omitempty 以保证回显。
	Rate   float64 `json:"rate"`
	IsFree bool    `json:"is_free,omitempty"`
	Badge  string  `json:"badge,omitempty"`
}

type managementAccount struct {
	AuthIndex      string                        `json:"auth_index"`
	Name           string                        `json:"name"`
	Label          string                        `json:"label,omitempty"`
	Email          string                        `json:"email,omitempty"`
	Profile        string                        `json:"transport_profile,omitempty"`
	Status         string                        `json:"status,omitempty"`
	Disabled       bool                          `json:"disabled,omitempty"`
	NeedsAuth      bool                          `json:"needs_reauth,omitempty"`
	PlanTier       string                        `json:"plan_tier,omitempty"`
	UserType       string                        `json:"user_type,omitempty"`
	PaidPlan       bool                          `json:"paid_plan,omitempty"`
	Remaining      float64                       `json:"remaining,omitempty"`
	Limit          float64                       `json:"limit,omitempty"`
	Used           float64                       `json:"used,omitempty"`
	AddOn          float64                       `json:"add_on,omitempty"`
	AddOnRemaining float64                       `json:"add_on_remaining,omitempty"`
	Shared         *qodercontrol.SharedQuota     `json:"shared,omitempty"`
	Dedicated      []qodercontrol.DedicatedQuota `json:"dedicated,omitempty"`
	AgentLimit     float64                       `json:"agent_limit,omitempty"`
	Exhausted      bool                          `json:"exhausted,omitempty"`
	Unit           string                        `json:"unit,omitempty"`
	ResetAt        *time.Time                    `json:"reset_at,omitempty"`
	PeriodStart    *time.Time                    `json:"period_start,omitempty"`
	PeriodEnd      *time.Time                    `json:"period_end,omitempty"`
	UpgradeURL     string                        `json:"upgrade_url,omitempty"`
	QuotaError     string                        `json:"quota_error,omitempty"`
	QuotaSyncedAt  *time.Time                    `json:"quota_synced_at,omitempty"`
	// Priority 是宿主路由优先级（数值越大越优先，缺省 0）；不带 omitempty，0 必须回显。
	Priority int `json:"priority"`
}

type profileUpdateRequest struct {
	AuthIndex string                     `json:"auth_index"`
	Profile   qoderauth.TransportProfile `json:"transport_profile"`
}

type quotaRefreshRequest struct {
	AuthIndex string `json:"auth_index"`
}

type managementQuotaResponse struct {
	AuthIndex string `json:"auth_index"`
	managementQuota
}

type managementQuota struct {
	PlanTier       string                        `json:"plan_tier,omitempty"`
	UserType       string                        `json:"user_type,omitempty"`
	PaidPlan       bool                          `json:"paid_plan,omitempty"`
	Remaining      float64                       `json:"remaining,omitempty"`
	Limit          float64                       `json:"limit,omitempty"`
	Used           float64                       `json:"used,omitempty"`
	AddOn          float64                       `json:"add_on,omitempty"`
	AddOnRemaining float64                       `json:"add_on_remaining,omitempty"`
	Shared         *qodercontrol.SharedQuota     `json:"shared,omitempty"`
	Dedicated      []qodercontrol.DedicatedQuota `json:"dedicated,omitempty"`
	AgentLimit     float64                       `json:"agent_limit,omitempty"`
	Exhausted      bool                          `json:"exhausted,omitempty"`
	Unit           string                        `json:"unit,omitempty"`
	ResetAt        *time.Time                    `json:"reset_at,omitempty"`
	PeriodStart    *time.Time                    `json:"period_start,omitempty"`
	PeriodEnd      *time.Time                    `json:"period_end,omitempty"`
	UpgradeURL     string                        `json:"upgrade_url,omitempty"`
	QuotaError     string                        `json:"quota_error,omitempty"`
	QuotaSyncedAt  *time.Time                    `json:"quota_synced_at,omitempty"`
}

func managementRegister() map[string]any {
	return map[string]any{
		"routes": []map[string]string{
			{"method": http.MethodGet, "path": "/qoder/accounts"},
			{"method": http.MethodPost, "path": "/qoder/accounts/profile"},
			{"method": http.MethodPost, "path": "/qoder/accounts/pat"},
			{"method": http.MethodPost, "path": "/qoder/accounts/quota/refresh"},
			{"method": http.MethodGet, "path": "/qoder/models"},
			{"method": http.MethodPost, "path": "/qoder/accounts/campaigns/refresh"},
			{"method": http.MethodPost, "path": "/qoder/accounts/campaigns/claim"},
			{"method": http.MethodPost, "path": "/qoder/accounts/activity/fetch"},
		},
		"resources": qoderWebResourceRegistration(),
	}
}

func qoderWebResourceRegistration() []map[string]string {
	names := []string{"index.html", "style.css", "api.js", "views.js", "app.js"}
	resources := make([]map[string]string, 0, len(names))
	for _, name := range names {
		resource := map[string]string{"path": "/" + name, "menu": ""}
		if name == "index.html" {
			resource["menu"] = "Qoder"
		}
		resources = append(resources, resource)
	}
	return resources
}

func (h managementHandler) HandleManagement(ctx context.Context, request pluginapi.ManagementRequest) (pluginapi.ManagementResponse, error) {
	switch h.kind {
	case "accounts":
		return defaultManagementService.accounts(ctx)
	case "profile":
		return defaultManagementService.updateProfile(ctx, request.Body)
	case "pat":
		return defaultManagementService.addPAT(ctx, request.Body)
	case "quota-refresh":
		return defaultManagementService.refreshQuota(ctx, request.Body)
	case "models":
		return defaultManagementService.models(ctx)
	case "campaigns-refresh":
		return defaultManagementService.refreshCampaigns(ctx, request.Body)
	case "campaign-claim":
		return defaultManagementService.claimCampaign(ctx, request.Body)
	case "activity-fetch":
		return defaultManagementService.fetchActivity(ctx, request.Body)
	case "web:index.html", "web:style.css", "web:api.js", "web:views.js", "web:app.js":
		asset, ok := qoderWebAssets[strings.TrimPrefix(h.kind, "web:")]
		if !ok {
			return pluginapi.ManagementResponse{StatusCode: http.StatusNotFound}, nil
		}
		return qoderWebResponse(asset), nil
	default:
		return pluginapi.ManagementResponse{StatusCode: http.StatusNotFound}, nil
	}
}

func (s *managementService) models(ctx context.Context) (pluginapi.ManagementResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, err := s.hostCall(pluginabi.MethodHostAuthList, nil)
	if err != nil {
		return pluginapi.ManagementResponse{}, err
	}
	var result struct {
		Files []pluginapi.HostAuthFileEntry `json:"files"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return pluginapi.ManagementResponse{}, fmt.Errorf("decode auth list: %w", err)
	}
	merged := make(map[string]managementModel)
	seenAuth := make(map[string]bool)
	for _, file := range result.Files {
		if !strings.EqualFold(file.Provider, qoderauth.Provider) && !strings.EqualFold(file.Type, qoderauth.Provider) || file.AuthIndex == "" {
			continue
		}
		// 同一文件双注册时只拉取一次上游（auth_index 去重，与 accounts 同因）。
		if seenAuth[file.AuthIndex] {
			continue
		}
		seenAuth[file.AuthIndex] = true
		rawAuth, getErr := s.hostCall(pluginabi.MethodHostAuthGet, pluginapi.HostAuthGetRequest{AuthIndex: file.AuthIndex})
		if getErr != nil {
			continue
		}
		var auth pluginapi.HostAuthGetResponse
		var storage qoderauth.StorageJSON
		if json.Unmarshal(rawAuth, &auth) != nil || json.Unmarshal(auth.JSON, &storage) != nil || storage.AccessToken == "" || s.fetchModels == nil {
			continue
		}
		models, fetchErr := s.fetchModels(ctxOrBackground(ctx), storage.ToCredential())
		if fetchErr != nil {
			continue
		}
		profile := string(storage.Profile)
		if profile == "" {
			profile = string(qoderauth.TransportProfileCosyAPI2)
		}
		for _, model := range models {
			id := strings.TrimSpace(model.ID)
			if id == "" {
				continue
			}
			name := displayNameForModel(id, model.Name)
			key := publicModelID(name)
			mergeKey := profile + "\x00" + key
			if _, exists := merged[mergeKey]; exists {
				continue
			}
			merged[mergeKey] = managementModel{
				AuthIndex: file.AuthIndex, ID: key, DisplayName: name, Profile: profile,
				Rate: model.PriceFactor, IsFree: model.IsFree, Badge: model.PromotionBadge,
			}
		}
	}
	models := make([]managementModel, 0, len(merged))
	for _, model := range merged {
		models = append(models, model)
	}
	sort.Slice(models, func(i, j int) bool {
		if models[i].ID != models[j].ID {
			return models[i].ID < models[j].ID
		}
		return models[i].Profile < models[j].Profile
	})
	return jsonManagementResponse(http.StatusOK, managementModelsResponse{Models: models})
}
