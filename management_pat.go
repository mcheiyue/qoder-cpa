package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/mcheiyue/qoder-cpa/internal/qoderauth"
	"github.com/mcheiyue/qoder-cpa/internal/qodertransport/cosy"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

type managementPATRequest struct {
	PAT            string `json:"pat"`
	Region         string `json:"region,omitempty"`
	HostCallbackID string `json:"host_callback_id,omitempty"`
	Name           string `json:"name,omitempty"`
}

func (s *managementService) addPAT(ctx context.Context, raw []byte) (pluginapi.ManagementResponse, error) {
	var request managementPATRequest
	if err := json.Unmarshal(raw, &request); err != nil || strings.TrimSpace(request.PAT) == "" {
		return jsonManagementError(http.StatusBadRequest, "pat is required"), nil
	}
	client := &http.Client{}
	if strings.TrimSpace(request.HostCallbackID) != "" {
		var err error
		client, err = newHostHTTPClient(request.HostCallbackID)
		if err != nil {
			return jsonManagementError(http.StatusBadRequest, err.Error()), nil
		}
	}
	cfg := defaultAuthService.oauthConfig
	profile := qoderauth.TransportProfileCosyAPI2
	if strings.EqualFold(request.Region, "cn") {
		cfg = defaultAuthService.oauthConfigCN
		profile = qoderauth.TransportProfileCosyCN
	}
	exchanged, err := qoderauth.ExchangePAT(ctxOrBackground(ctx), qoderauth.PATExchangeRequest{Config: cfg, Client: client, PAT: request.PAT})
	if err != nil {
		return jsonManagementError(http.StatusBadGateway, err.Error()), nil
	}
	exchanged.Credential.Profile = profile
	runtime, err := cosy.DeriveRuntimeFields(nil, cosy.RuntimeFieldInput{
		UID: exchanged.Credential.UserID, DataPolicyAgreed: true,
		SecurityOAuthToken: exchanged.Credential.AccessToken,
	})
	if err != nil {
		return pluginapi.ManagementResponse{}, fmt.Errorf("derive PAT runtime fields: %w", err)
	}
	exchanged.Credential.RuntimeInfo = runtime.EncryptUserInfo
	exchanged.Credential.RuntimeKey = runtime.Key
	data, err := authData(exchanged.Credential, request.Name)
	if err != nil {
		return jsonManagementError(http.StatusBadGateway, err.Error()), nil
	}
	name := data.FileName
	if strings.TrimSpace(request.Name) != "" {
		name = strings.TrimSpace(request.Name)
	}
	if _, err := s.hostCall(pluginabi.MethodHostAuthSave, pluginapi.HostAuthSaveRequest{Name: name, JSON: data.StorageJSON}); err != nil {
		return jsonManagementError(http.StatusBadGateway, "account save failed"), nil
	}
	return jsonManagementResponse(http.StatusOK, map[string]any{"auth_index": data.ID, "label": data.Label, "region": request.Region})
}
