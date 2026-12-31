package qodercontrol

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/mcheiyue/qoder-cpa/internal/qoderauth"
	"github.com/mcheiyue/qoder-cpa/internal/qoderidentity"
	"github.com/mcheiyue/qoder-cpa/internal/qodertransport/cosy"
)

// Model describes a model in the Qoder catalog.
type Model struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	IsReasoning     bool   `json:"is_reasoning"`
	MaxInputTokens  int    `json:"max_input_tokens"`
	MaxOutputTokens int    `json:"max_output_tokens"`
	// PriceFactor 是上游倍率，0 是免费档的有效取值而非「缺省」，不能用零值表示未标注。
	PriceFactor float64 `json:"price_factor"`
	IsFree      bool    `json:"is_free"`
	// PromotionBadge 是上游促销角标（如「错峰2折」），空串表示该模型无促销。
	PromotionBadge string `json:"promotion_badge,omitempty"`
}

func (m *Model) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID               string          `json:"id"`
		Key              string          `json:"key"`
		Name             string          `json:"name"`
		DisplayName      string          `json:"display_name"`
		DisplayNameCamel string          `json:"displayName"`
		IsReasoning      bool            `json:"is_reasoning"`
		MaxInputTokens   int             `json:"max_input_tokens"`
		MaxOutputTokens  json.RawMessage `json:"max_output_tokens"`
		MaxOutputCamel   json.RawMessage `json:"maxOutputTokens"`
		PriceFactor      float64         `json:"price_factor"`
		IsFree           bool            `json:"is_free"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return err
	}
	m.ID = firstString(wire.ID, wire.Key)
	m.Name = modelDisplayName(m.ID, wire.DisplayName, wire.DisplayNameCamel, wire.Name)
	m.IsReasoning = wire.IsReasoning
	m.MaxInputTokens = wire.MaxInputTokens
	m.MaxOutputTokens = positiveJSONInt(wire.MaxOutputTokens)
	if m.MaxOutputTokens == 0 {
		m.MaxOutputTokens = positiveJSONInt(wire.MaxOutputCamel)
	}
	m.PriceFactor = wire.PriceFactor
	m.IsFree = wire.IsFree
	// 促销角标只存在于签名目录（本路径的 /v1/models 响应没有 promotion 结构）。
	return nil
}

type modelsResponse struct {
	Data []Model `json:"data"`
}

// FetchModels retrieves the dynamic model catalog from Qoder.
// Returns an empty slice on empty response (no fake models).
// Returns ErrModelUnavailable on upstream failure.
func (c *Client) FetchModels(ctx context.Context, cred qoderauth.Credential) ([]Model, error) {
	if cred.RuntimeInfo != "" && cred.RuntimeKey != "" {
		return c.fetchSignedModels(ctx, cred)
	}
	body, err := c.doRequest(ctx, http.MethodGet, c.buildURL("/v1/models"), cred.AccessToken)
	if err != nil {
		if _, ok := err.(*UpstreamError); ok {
			return nil, ErrModelUnavailable
		}
		return nil, ErrModelUnavailable
	}
	if len(body) == 0 {
		return nil, nil
	}
	var mr modelsResponse
	if err := json.Unmarshal(body, &mr); err != nil {
		return nil, ErrModelUnavailable
	}
	return mr.Data, nil
}

func (c *Client) fetchSignedModels(ctx context.Context, cred qoderauth.Credential) ([]Model, error) {
	ep := cosy.EndpointAPI2
	if cred.Profile == qoderauth.TransportProfileCosyAPI3 {
		ep = cosy.EndpointAPI3
	}
	if cred.Profile == qoderauth.TransportProfileCosyCN {
		ep = cosy.EndpointCN
	}
	requestID := make([]byte, 16)
	if _, err := rand.Read(requestID); err != nil {
		return nil, ErrModelUnavailable
	}
	identity := qoderidentity.Desktop()
	parts, err := cosy.BuildCatalogRequestAt(ep, cosy.RuntimeFields{
		EncryptUserInfo: cred.RuntimeInfo,
		Key:             cred.RuntimeKey,
	}, "qoder-"+hex.EncodeToString(requestID), identity.CosyVersion, time.Now())
	if err != nil {
		return nil, ErrModelUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parts.URL, nil)
	if err != nil {
		return nil, ErrModelUnavailable
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("Authorization", parts.Authorization)
	req.Header.Set("Cosy-Business-Product", identity.BusinessProduct)
	req.Header.Set("Cosy-Business-Type", "agent")
	req.Header.Set("Cosy-ClientType", identity.ClientType)
	req.Header.Set("Cosy-Data-Policy", identity.DataPolicy)
	req.Header.Set("Cosy-Date", parts.Date)
	req.Header.Set("Cosy-Key", parts.CosyKey)
	if cred.MachineID != "" {
		req.Header.Set("Cosy-MachineId", string(cred.MachineID))
		req.Header.Set("Cosy-MachineToken", string(cred.MachineID))
		req.Header.Set("Cosy-MachineType", identity.MachineType)
	}
	req.Header.Set("Cosy-MachineOS", identity.MachineOS)
	req.Header.Set("Cosy-MachineHostname", identity.MachineHostname)
	req.Header.Set("Cosy-Scene", identity.Scene)
	req.Header.Set("Cosy-User", cred.UserID)
	if cred.OrganizationID != "" {
		req.Header.Set("Cosy-Organization-Id", cred.OrganizationID)
	}
	if len(cred.OrganizationTags) > 0 {
		req.Header.Set("Cosy-Organization-Tags", strings.Join(cred.OrganizationTags, ","))
	}
	req.Header.Set("Cosy-Version", parts.CosyVersion)
	req.Header.Set("Login-Version", "v2")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, ErrModelUnavailable
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, c.config.BodyLimit+1))
	if err != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 || int64(len(body)) > c.config.BodyLimit {
		return nil, ErrModelUnavailable
	}
	decoded := cosy.DecodeBody(body)
	if len(decoded) == 0 {
		return nil, ErrModelUnavailable
	}
	if int64(len(decoded)) > c.config.BodyLimit {
		return nil, ErrModelUnavailable
	}
	models, err := parseCatalog(decoded)
	if err != nil || len(models) == 0 {
		return nil, ErrModelUnavailable
	}
	return models, nil
}

func parseCatalog(raw []byte) ([]Model, error) {
	var value any
	if err := json.Unmarshal(bytes.TrimSpace(raw), &value); err != nil {
		return nil, err
	}
	return collectModels(value), nil
}

func collectModels(value any) []Model {
	seen := map[string]struct{}{}
	models := make([]Model, 0)
	appendModel := func(typed map[string]any) {
		id := strings.TrimSpace(stringValue(typed["key"]))
		if id == "" {
			id = strings.TrimSpace(stringValue(typed["id"]))
		}
		if id == "" {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		maxOutputTokens := positiveInt(floatValue(typed["max_output_tokens"]))
		if maxOutputTokens == 0 {
			maxOutputTokens = positiveInt(floatValue(typed["maxOutputTokens"]))
		}
		models = append(models, Model{
			ID:              id,
			Name:            modelDisplayName(id, stringValue(typed["display_name"]), stringValue(typed["displayName"]), stringValue(typed["name"])),
			IsReasoning:     boolValue(typed["is_reasoning"]),
			MaxInputTokens:  intValue(typed["max_input_tokens"]),
			MaxOutputTokens: maxOutputTokens,
			PriceFactor:     floatValue(typed["price_factor"]),
			IsFree:          boolValue(typed["is_free"]),
			PromotionBadge:  promotionBadge(typed["promotion"]),
		})
	}
	var collectGroup func(any)
	collectGroup = func(node any) {
		switch typed := node.(type) {
		case []any:
			for _, item := range typed {
				collectGroup(item)
			}
		case map[string]any:
			appendModel(typed)
			for _, child := range typed {
				collectGroup(child)
			}
		}
	}
	var collectNamedGroup func(any, string) bool
	collectNamedGroup = func(node any, name string) bool {
		found := false
		switch typed := node.(type) {
		case []any:
			for _, item := range typed {
				found = collectNamedGroup(item, name) || found
			}
		case map[string]any:
			if group, ok := typed[name]; ok {
				found = true
				collectGroup(group)
			}
			for key, child := range typed {
				if key != name {
					found = collectNamedGroup(child, name) || found
				}
			}
		}
		return found
	}
	hasApp := collectNamedGroup(value, "app")
	hasChat := collectNamedGroup(value, "chat")
	if !hasChat && !hasApp {
		collectGroup(value)
	}
	return models
}

func modelDisplayName(id string, values ...string) string {
	id = strings.TrimSpace(id)
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" && !strings.EqualFold(value, id) {
			return value
		}
	}
	return id
}

func stringValue(value any) string {
	s, _ := value.(string)
	return s
}

func firstString(values ...any) string {
	for _, value := range values {
		if s := strings.TrimSpace(stringValue(value)); s != "" {
			return s
		}
	}
	return ""
}

func boolValue(value any) bool {
	b, _ := value.(bool)
	return b
}

func positiveJSONInt(raw json.RawMessage) int {
	if len(raw) == 0 || string(raw) == "null" {
		return 0
	}
	value, err := strconv.ParseFloat(string(raw), 64)
	if err != nil {
		return 0
	}
	return positiveInt(value)
}

func positiveInt(value float64) int {
	if value <= 0 || math.Trunc(value) != value {
		return 0
	}
	candidate := int(value)
	if float64(candidate) != value {
		return 0
	}
	return candidate
}

func intValue(value any) int {
	switch v := value.(type) {
	case float64:
		return int(v)
	case int:
		return v
	case json.Number:
		n, _ := v.Int64()
		return int(n)
	}
	return 0
}

func floatValue(value any) float64 {
	f, _ := value.(float64)
	return f
}

// promotionBadge 取促销角标：上游给的是 {en,zh} 双语对象，面板是中文界面故优先 zh。
func promotionBadge(value any) string {
	promo, ok := value.(map[string]any)
	if !ok {
		return ""
	}
	switch badge := promo["badge"].(type) {
	case string:
		return strings.TrimSpace(badge)
	case map[string]any:
		for _, key := range []string{"zh", "en"} {
			if text := strings.TrimSpace(stringValue(badge[key])); text != "" {
				return text
			}
		}
	}
	return ""
}
