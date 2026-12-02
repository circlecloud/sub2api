package admin

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// KiroOAuthHandler handles Kiro Builder ID OAuth-related operations.
type KiroOAuthHandler struct {
	kiroOAuthService *service.KiroOAuthService
}

// NewKiroOAuthHandler creates a new Kiro OAuth handler.
func NewKiroOAuthHandler(kiroOAuthService *service.KiroOAuthService) *KiroOAuthHandler {
	return &KiroOAuthHandler{kiroOAuthService: kiroOAuthService}
}

type KiroStartDeviceAuthRequest struct {
	Region  string `json:"region"`
	ProxyID *int64 `json:"proxy_id"`
}

type KiroStartDeviceAuthResponse struct {
	SessionID               string `json:"session_id"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int64  `json:"expires_in"`
	Interval                int    `json:"interval"`
	Region                  string `json:"region"`
}

// StartDeviceAuth starts AWS Builder ID device authorization for Kiro.
// POST /api/v1/admin/kiro/oauth/device/start
func (h *KiroOAuthHandler) StartDeviceAuth(c *gin.Context) {
	var req KiroStartDeviceAuthRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		if !errors.Is(err, io.EOF) {
			response.BadRequest(c, "Invalid request: "+err.Error())
			return
		}
		// Allow empty body for the default region.
		req = KiroStartDeviceAuthRequest{}
	}

	session, err := h.kiroOAuthService.StartBuilderIDDeviceFlow(c.Request.Context(), req.Region, req.ProxyID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	expiresIn := int64(0)
	if !session.ExpiresAt.IsZero() {
		expiresIn = int64((time.Until(session.ExpiresAt) + time.Second - time.Nanosecond) / time.Second)
		if expiresIn < 0 {
			expiresIn = 0
		}
	}
	response.Success(c, KiroStartDeviceAuthResponse{
		SessionID:               session.ID,
		UserCode:                session.UserCode,
		VerificationURI:         session.VerificationURI,
		VerificationURIComplete: session.VerificationURIComplete,
		ExpiresIn:               expiresIn,
		Interval:                session.Interval,
		Region:                  session.Region,
	})
}

type KiroIAMSSOStartRequest struct {
	Region      string `json:"region"`
	StartURL    string `json:"start_url"`
	RedirectURI string `json:"redirect_uri"`
	ProxyID     *int64 `json:"proxy_id"`
}

type KiroIAMSSOStartResponse struct {
	SessionID    string `json:"session_id"`
	AuthorizeURL string `json:"authorize_url"`
	ExpiresIn    int64  `json:"expires_in"`
	Region       string `json:"region"`
}

type KiroIAMSSOCompleteRequest struct {
	SessionID   string `json:"session_id" binding:"required"`
	CallbackURL string `json:"callback_url" binding:"required"`
}

// StartIAMSSOLogin starts an IAM Identity Center authorization-code login for Kiro.
// POST /api/v1/admin/kiro/oauth/iam-sso/start
func (h *KiroOAuthHandler) StartIAMSSOLogin(c *gin.Context) {
	var req KiroIAMSSOStartRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		if !errors.Is(err, io.EOF) {
			response.BadRequest(c, "Invalid request: "+err.Error())
			return
		}
		req = KiroIAMSSOStartRequest{}
	}
	result, err := h.kiroOAuthService.StartIAMSSOLogin(c.Request.Context(), service.KiroIAMSSOLoginInput{
		Region:      req.Region,
		StartURL:    req.StartURL,
		RedirectURI: req.RedirectURI,
		ProxyID:     req.ProxyID,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, KiroIAMSSOStartResponse{
		SessionID:    result.SessionID,
		AuthorizeURL: result.AuthorizeURL,
		ExpiresIn:    result.ExpiresIn,
		Region:       result.Region,
	})
}

// CompleteIAMSSOLogin exchanges an IAM Identity Center callback URL for Kiro tokens.
// POST /api/v1/admin/kiro/oauth/iam-sso/complete
func (h *KiroOAuthHandler) CompleteIAMSSOLogin(c *gin.Context) {
	var req KiroIAMSSOCompleteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	tokenInfo, err := h.kiroOAuthService.CompleteIAMSSOLogin(c.Request.Context(), strings.TrimSpace(req.SessionID), strings.TrimSpace(req.CallbackURL))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, KiroTokenResponse{
		TokenInfo:   summarizeKiroTokenInfo(tokenInfo),
		Credentials: h.kiroOAuthService.BuildAccountCredentials(tokenInfo),
	})
}

type KiroPollDeviceAuthRequest struct {
	SessionID string `json:"session_id" binding:"required"`
}

type KiroTokenSummary struct {
	TokenType       string `json:"token_type,omitempty"`
	ExpiresAt       int64  `json:"expires_at,omitempty"`
	ExpiresIn       int64  `json:"expires_in,omitempty"`
	Region          string `json:"region,omitempty"`
	AuthRegion      string `json:"auth_region,omitempty"`
	APIRegion       string `json:"api_region,omitempty"`
	AuthMethod      string `json:"auth_method,omitempty"`
	ProfileARN      string `json:"profile_arn,omitempty"`
	Scope           string `json:"scope,omitempty"`
	ClientID        string `json:"client_id,omitempty"`
	HasRefreshToken bool   `json:"has_refresh_token"`
}

type KiroTokenResponse struct {
	TokenInfo   *KiroTokenSummary `json:"token_info"`
	Credentials map[string]any    `json:"credentials"`
}

type KiroPollDeviceAuthResponse struct {
	Status      string            `json:"status"`
	Interval    int               `json:"interval,omitempty"`
	TokenInfo   *KiroTokenSummary `json:"token_info,omitempty"`
	Credentials map[string]any    `json:"credentials,omitempty"`
	Error       string            `json:"error,omitempty"`
}

// PollDeviceAuth polls AWS Builder ID device authorization status for Kiro.
// POST /api/v1/admin/kiro/oauth/device/poll
func (h *KiroOAuthHandler) PollDeviceAuth(c *gin.Context) {
	var req KiroPollDeviceAuthRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	result, err := h.kiroOAuthService.PollBuilderIDDeviceFlow(c.Request.Context(), strings.TrimSpace(req.SessionID))
	if err != nil {
		if status := kiroDevicePollStatusFromError(err); status != "" {
			response.Success(c, KiroPollDeviceAuthResponse{Status: status, Error: err.Error()})
			return
		}
		response.ErrorFrom(c, err)
		return
	}

	resp := KiroPollDeviceAuthResponse{
		Status:   result.Status,
		Interval: result.Interval,
	}
	if result.TokenInfo != nil {
		resp.TokenInfo = summarizeKiroTokenInfo(result.TokenInfo)
		resp.Credentials = h.kiroOAuthService.BuildAccountCredentials(result.TokenInfo)
	}
	response.Success(c, resp)
}

type KiroRefreshTokenRequest struct {
	Credentials   map[string]any `json:"credentials"`
	RefreshToken  string         `json:"refresh_token"`
	ProxyID       *int64         `json:"proxy_id"`
	ClientID      string         `json:"client_id"`
	ClientSecret  string         `json:"client_secret"`
	Region        string         `json:"region"`
	AuthRegion    string         `json:"auth_region"`
	APIRegion     string         `json:"api_region"`
	AuthMethod    string         `json:"auth_method"`
	ProfileARN    string         `json:"profile_arn"`
	MachineID     string         `json:"machine_id"`
	KiroVersion   string         `json:"kiro_version"`
	SystemVersion string         `json:"system_version"`
	NodeVersion   string         `json:"node_version"`
}

// RefreshToken refreshes a Kiro OAuth token.
// POST /api/v1/admin/kiro/oauth/refresh-token
func (h *KiroOAuthHandler) RefreshToken(c *gin.Context) {
	var req KiroRefreshTokenRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	input := service.KiroRefreshTokenInput{
		RefreshToken:  firstKiroRequestString(req.RefreshToken, req.Credentials, "refresh_token", "refreshToken"),
		ClientID:      firstKiroRequestString(req.ClientID, req.Credentials, "client_id", "clientId"),
		ClientSecret:  firstKiroRequestString(req.ClientSecret, req.Credentials, "client_secret", "clientSecret"),
		Region:        firstKiroRequestString(req.Region, req.Credentials, "region"),
		AuthRegion:    firstKiroRequestString(req.AuthRegion, req.Credentials, "auth_region", "authRegion"),
		APIRegion:     firstKiroRequestString(req.APIRegion, req.Credentials, "api_region", "apiRegion"),
		AuthMethod:    firstKiroRequestString(req.AuthMethod, req.Credentials, "auth_method", "authMethod"),
		ProfileARN:    firstKiroRequestString(req.ProfileARN, req.Credentials, "profile_arn", "profileArn"),
		MachineID:     firstKiroRequestString(req.MachineID, req.Credentials, "machine_id", "machineId"),
		KiroVersion:   firstKiroRequestString(req.KiroVersion, req.Credentials, "kiro_version", "kiroVersion"),
		SystemVersion: firstKiroRequestString(req.SystemVersion, req.Credentials, "system_version", "systemVersion"),
		NodeVersion:   firstKiroRequestString(req.NodeVersion, req.Credentials, "node_version", "nodeVersion"),
		ProxyID:       req.ProxyID,
	}
	if strings.TrimSpace(input.RefreshToken) == "" {
		response.BadRequest(c, "refresh_token is required")
		return
	}
	method := strings.ToLower(strings.TrimSpace(input.AuthMethod))
	requiresClientCredentials := method == "idc" || method == "builder-id" || method == "builder_id" || method == "builderid" || method == "iam" || method == "iam-sso" || method == "iam_sso" || method == "enterprise" || strings.TrimSpace(input.ClientID) != "" || strings.TrimSpace(input.ClientSecret) != ""
	if requiresClientCredentials && strings.TrimSpace(input.ClientID) == "" {
		response.BadRequest(c, "client_id is required")
		return
	}
	if requiresClientCredentials && strings.TrimSpace(input.ClientSecret) == "" {
		response.BadRequest(c, "client_secret is required")
		return
	}

	tokenInfo, err := h.kiroOAuthService.RefreshToken(c.Request.Context(), input)
	if err != nil {
		response.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	response.Success(c, KiroTokenResponse{
		TokenInfo:   summarizeKiroTokenInfo(tokenInfo),
		Credentials: h.kiroOAuthService.BuildAccountCredentials(tokenInfo),
	})
}

type KiroImportTokenRequest struct {
	TokenJSON string `json:"token_json" binding:"required"`
}

// ImportToken imports a Kiro token JSON payload.
// POST /api/v1/admin/kiro/oauth/import-token
func (h *KiroOAuthHandler) ImportToken(c *gin.Context) {
	var req KiroImportTokenRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	if strings.TrimSpace(req.TokenJSON) == "" {
		response.BadRequest(c, "token_json is required")
		return
	}

	tokenInfo, err := h.kiroOAuthService.ImportTokenJSON(c.Request.Context(), req.TokenJSON)
	if err != nil {
		response.BadRequest(c, "Invalid token_json: "+err.Error())
		return
	}
	response.Success(c, KiroTokenResponse{
		TokenInfo:   summarizeKiroTokenInfo(tokenInfo),
		Credentials: h.kiroOAuthService.BuildAccountCredentials(tokenInfo),
	})
}

func summarizeKiroTokenInfo(tokenInfo *service.KiroTokenInfo) *KiroTokenSummary {
	if tokenInfo == nil {
		return nil
	}
	return &KiroTokenSummary{
		TokenType:       tokenInfo.TokenType,
		ExpiresAt:       tokenInfo.ExpiresAt,
		ExpiresIn:       tokenInfo.ExpiresIn,
		Region:          tokenInfo.Region,
		AuthRegion:      tokenInfo.AuthRegion,
		APIRegion:       tokenInfo.APIRegion,
		AuthMethod:      tokenInfo.AuthMethod,
		ProfileARN:      tokenInfo.ProfileARN,
		Scope:           tokenInfo.Scope,
		ClientID:        tokenInfo.ClientID,
		HasRefreshToken: strings.TrimSpace(tokenInfo.RefreshToken) != "",
	}
}

func kiroDevicePollStatusFromError(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "access_denied") || strings.Contains(msg, "denied"):
		return "access_denied"
	case strings.Contains(msg, "expired"):
		return "expired"
	case strings.Contains(msg, "authorization error"):
		return "error"
	default:
		return ""
	}
}

func firstKiroRequestString(primary string, credentials map[string]any, keys ...string) string {
	if value := strings.TrimSpace(primary); value != "" {
		return value
	}
	for _, key := range keys {
		if value, ok := credentials[key].(string); ok && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
