package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// groupModelsDiscoveryError preserves the gateway error type while allowing the
// page endpoints to use their existing application-error envelope.
type groupModelsDiscoveryError struct{ error }

func (e *groupModelsDiscoveryError) Unwrap() error { return e.error }

func groupModelsCatalogErrorType(err error) string {
	var discoveryErr *groupModelsDiscoveryError
	if errors.As(err, &discoveryErr) {
		return "upstream_error"
	}
	return "api_error"
}

type groupModelsCatalogMode bool

const (
	groupModelsRaw       groupModelsCatalogMode = false
	groupModelsDiscovery groupModelsCatalogMode = true
)

func modelCatalogMode(c *gin.Context) groupModelsCatalogMode {
	if c.Param("model") != "" {
		return groupModelsRaw
	}
	return groupModelsDiscovery
}

// groupModelsCatalog distinguishes public discovery from the raw inventory used
// to retrieve a model. Neither mode applies key-specific or HTTP conditions.
func (h *GatewayHandler) groupModelsCatalog(ctx context.Context, group *service.Group, platform string, mode groupModelsCatalogMode) (*service.OpenAIModelsResponse, *service.Account, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if platform == service.PlatformOpenAI && group.Platform == service.PlatformOpenAI && group.CodexModelsManifestConfig.Enabled {
		if h.openAIGatewayService == nil {
			return nil, nil, infraerrors.New(http.StatusInternalServerError, "", "OpenAI model discovery is not configured")
		}
		catalog, account, err := h.openAIGatewayService.FetchPinnedOpenAIModelsList(ctx, group, h.maxAccountSwitches, "")
		if err == nil {
			return catalog, account, nil
		}
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		if !noModelDiscoveryAccounts(err) {
			return nil, nil, &groupModelsDiscoveryError{err}
		}
	}
	models, err := h.localModelIDsForGroup(ctx, group, platform, mode)
	if err != nil {
		return nil, nil, err
	}
	var catalog any = buildCompatibleModelsListResponse(models, platform)
	if platform == service.PlatformGrok {
		catalog = gin.H{"object": "list", "data": buildGrokModelsList(models)}
	}
	body, err := json.Marshal(catalog)
	if err != nil {
		return nil, nil, infraerrors.New(http.StatusInternalServerError, "", "Failed to encode model catalogue").WithCause(err)
	}
	if platform == service.PlatformOpenAI && h.gatewayService != nil {
		body, err = h.gatewayService.ApplySIWCModelsListMetadata(ctx, &group.ID, body)
		if err != nil {
			return nil, nil, err
		}
	}
	return &service.OpenAIModelsResponse{Body: body, ETag: service.CodexModelsManifestETag(body)}, nil, nil
}

func (h *GatewayHandler) pinnedOpenAIModels(c *gin.Context, group *service.Group) {
	catalog, account, err := h.groupModelsCatalog(c.Request.Context(), group, service.PlatformOpenAI, modelCatalogMode(c))
	if c.Request.Context().Err() != nil {
		return
	}
	if err != nil {
		writeOpenAIModelsError(c, infraerrors.Code(err), groupModelsCatalogErrorType(err), infraerrors.Message(err))
		return
	}
	if account != nil {
		setOpsSelectedAccount(c, account.ID, account.Platform)
	}
	catalog.NotModified = service.CodexModelsManifestETagMatches(c.GetHeader("If-None-Match"), catalog.ETag)
	writeOpenAIModelsResponse(c, catalog)
}

func noModelDiscoveryAccounts(err error) bool {
	return errors.Is(err, service.ErrNoAvailableAccounts) || errors.Is(err, service.ErrNoPinnedCodexModelsAccounts)
}

func (h *GatewayHandler) localModelIDsForGroup(ctx context.Context, group *service.Group, platform string, mode groupModelsCatalogMode) ([]string, error) {
	var models []string
	restricted := false
	if h.gatewayService != nil {
		if platform == service.PlatformComposite {
			var err error
			models, restricted, err = h.compositeModelsCatalog(ctx, &group.ID, "", true, true, mode)
			if err != nil {
				return nil, err
			}
		} else {
			var err error
			if mode == groupModelsDiscovery {
				models, err = h.gatewayService.GetDiscoveryModelsWithError(ctx, &group.ID, platform)
			} else {
				models, err = h.gatewayService.GetAvailableModelsWithError(ctx, &group.ID, platform)
			}
			if err != nil {
				return nil, err
			}
			restricted = (models != nil && len(models) == 0) || h.gatewayService.HasRestrictedChannelModelInventory(ctx, &group.ID, platform)
		}
	}
	var fallback []string
	needsFallback := len(models) == 0 || (platform == service.PlatformAnthropic && group.ModelAllowlistEnabled())
	if !restricted && needsFallback {
		fallback = defaultModelIDsForPlatform(platform)
		if mode == groupModelsDiscovery {
			var err error
			fallback, err = h.discoveryFallbackModelIDs(ctx, platform)
			if err != nil {
				return nil, err
			}
		}
	}
	if group.ModelAllowlistEnabled() {
		if mode == groupModelsDiscovery && h.gatewayService != nil {
			var err error
			fallback, err = h.gatewayService.DiscoveryFallbackModels(ctx, &group.ID, platform, fallback)
			if err != nil {
				return nil, err
			}
		}
	}
	source := models
	if group.ModelAllowlistEnabled() {
		source = modelListingSource(platform, models, fallback)
	} else if len(source) == 0 {
		source = fallback
	}
	if platform == service.PlatformAnthropic && h.gatewayService != nil && len(source) > 0 {
		expanded := h.gatewayService.ExpandAnthropicLongContextModels(ctx, group, source)
		// Channel-authorized native variants remain independent discovery sources.
		fallback = mergeModelIDs(fallback, expanded[len(source):])
		source = expanded
	}
	if group.ModelAllowlistEnabled() {
		if mode == groupModelsDiscovery {
			return h.filterDiscoveryGroupModels(ctx, group, platform, source, fallback, "", true)
		}
		return group.ModelAllowlist.FilterForListing(source), nil
	}
	return source, nil
}

// filterDiscoveryGroupModels keeps normalized permission aliases tied to their
// independent source instead of materializing hidden IDs from an AG contribution.
func (h *GatewayHandler) filterDiscoveryGroupModels(ctx context.Context, group *service.Group, platform string, source, fallback []string, endpoint string, includeSystemOne bool) ([]string, error) {
	filtered := group.ModelAllowlist.FilterForListing(source)
	var antigravitySources []string
	if platform == service.PlatformAntigravity {
		antigravitySources = source
	} else if platform == service.PlatformComposite || platform == service.PlatformAnthropic || platform == service.PlatformGemini || platform == "" {
		hasSources := false
		if h.gatewayService != nil {
			provider := platform
			if provider == service.PlatformComposite {
				provider = service.PlatformAntigravity
			}
			var err error
			antigravitySources, hasSources, err = h.gatewayService.GetAntigravityDiscoveryModelsWithError(ctx, &group.ID, provider)
			if err != nil {
				return nil, err
			}
		}
		if platform == service.PlatformComposite && !hasSources && len(fallback) > 0 {
			var err error
			antigravitySources, err = h.discoveryFallbackModelIDs(ctx, service.PlatformAntigravity)
			if err != nil {
				return nil, err
			}
		}
	} else {
		return filtered, nil
	}
	if len(antigravitySources) == 0 {
		return filtered, nil
	}
	var legacy []string
	if platform == service.PlatformComposite {
		for _, provider := range domain.CompositePrecedencePlatformIDs() {
			if provider == service.PlatformAntigravity || (provider == service.PlatformTypeSafe && !includeSystemOne) {
				continue
			}
			var native []string
			hasSources := false
			if h.gatewayService != nil {
				var err error
				native, hasSources, err = h.gatewayService.GetNonAntigravityDiscoveryModelsWithError(ctx, &group.ID, provider)
				if err != nil {
					return nil, err
				}
			}
			if native == nil && (hasSources || len(fallback) > 0) && !service.IsMultiProtocolAPIKeyProvider(provider) && (h.gatewayService == nil || !h.gatewayService.HasRestrictedChannelModelInventory(ctx, &group.ID, provider)) {
				native = defaultModelIDsForPlatform(provider)
			}
			legacy = mergeModelIDs(legacy, native)
		}
		if h.gatewayService != nil {
			if routes, err := h.gatewayService.GetCompositeRouteModels(ctx, &group.ID, endpoint, includeSystemOne); err == nil {
				legacy = mergeModelIDs(legacy, routes)
			}
		}
	} else if platform != service.PlatformAntigravity {
		var native []string
		hasSources := false
		if h.gatewayService != nil {
			var err error
			native, hasSources, err = h.gatewayService.GetNonAntigravityDiscoveryModelsWithError(ctx, &group.ID, platform)
			if err != nil {
				return nil, err
			}
		}
		nativeFallback := fallback
		if native == nil && hasSources && nativeFallback == nil && (h.gatewayService == nil || !h.gatewayService.HasRestrictedChannelModelInventory(ctx, &group.ID, platform)) {
			nativeFallback = defaultModelIDsForPlatform(platform)
		}
		legacy = modelListingSource(platform, native, nativeFallback)
	}
	return service.FilterDiscoveryGroupModelIDs(group.ModelAllowlist, source, legacy, antigravitySources), nil
}

func (h *GatewayHandler) routeGroupModels(c *gin.Context, groups []*service.Group) {
	bodies := make([][]byte, 0, len(groups))
	for _, group := range groups {
		platform := group.Platform
		if forced, ok := middleware2.GetForcePlatformFromContext(c); ok && forced != "" {
			platform = forced
		}
		catalog, account, err := h.groupModelsCatalog(c.Request.Context(), group, platform, modelCatalogMode(c))
		if c.Request.Context().Err() != nil {
			return
		}
		if err != nil {
			writeOpenAIModelsError(c, infraerrors.Code(err), groupModelsCatalogErrorType(err), infraerrors.Message(err))
			return
		}
		if account != nil {
			setOpsSelectedAccount(c, account.ID, account.Platform)
		}
		bodies = append(bodies, catalog.Body)
	}
	response, err := mergeModelDiscoveryResponses(bodies, false, c.GetHeader("If-None-Match"))
	if err != nil {
		writeOpenAIModelsError(c, http.StatusInternalServerError, "api_error", err.Error())
		return
	}
	if c.Param("model") != "" {
		response.NotModified = false
	}
	writeOpenAIModelsResponse(c, response)
}

// Each entry keeps the metadata of its first authorized group. This makes
// duplicates stable without borrowing capabilities from unrelated groups.
func mergeModelDiscoveryResponses(bodies [][]byte, codex bool, ifNoneMatch string) (*service.OpenAIModelsResponse, error) {
	if len(bodies) == 1 {
		etag := service.CodexModelsManifestETag(bodies[0])
		return &service.OpenAIModelsResponse{Body: bodies[0], ETag: etag, NotModified: service.CodexModelsManifestETagMatches(ifNoneMatch, etag)}, nil
	}
	field, idField := "data", "id"
	if codex {
		field, idField = "models", "slug"
	}
	entries := make([]json.RawMessage, 0)
	seen := make(map[string]bool)
	envelope := make(map[string]json.RawMessage)
	for i, body := range bodies {
		var source map[string]json.RawMessage
		if err := json.Unmarshal(body, &source); err != nil {
			return nil, err
		}
		if i == 0 {
			envelope = source
		}
		var models []json.RawMessage
		if err := json.Unmarshal(source[field], &models); err != nil {
			return nil, err
		}
		for _, raw := range models {
			var entry map[string]json.RawMessage
			if err := json.Unmarshal(raw, &entry); err != nil {
				return nil, err
			}
			var id string
			if err := json.Unmarshal(entry[idField], &id); err != nil {
				return nil, err
			}
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			entries = append(entries, raw)
		}
	}
	if !codex {
		envelope["object"] = json.RawMessage(`"list"`)
	}
	envelope[field], _ = json.Marshal(entries)
	body, err := json.Marshal(envelope)
	if err != nil {
		return nil, err
	}
	etag := service.CodexModelsManifestETag(body)
	return &service.OpenAIModelsResponse{Body: body, ETag: etag, NotModified: service.CodexModelsManifestETagMatches(ifNoneMatch, etag)}, nil
}

func writeOpenAIModelsError(c *gin.Context, status int, errorType, message string) {
	c.JSON(status, gin.H{"error": gin.H{"type": errorType, "message": message}})
}

func writeOpenAIModelsResponse(c *gin.Context, manifest *service.OpenAIModelsResponse) {
	apiKey, _ := middleware2.GetAPIKeyFromContext(c)
	if apiKeyModelRestricted(apiKey) {
		field, idField := "data", "id"
		var envelope map[string]json.RawMessage
		if json.Unmarshal(manifest.Body, &envelope) == nil {
			if _, ok := envelope["models"]; ok {
				field, idField = "models", "slug"
			}
		}
		body, err := filterAPIKeyModelCatalog(manifest.Body, apiKey, field, idField)
		if err != nil {
			writeOpenAIModelsError(c, http.StatusBadGateway, "upstream_error", "Invalid model catalogue")
			return
		}
		filtered := *manifest
		filtered.Body = body
		filtered.ETag = service.CodexModelsManifestETag(body)
		filtered.NotModified = service.CodexModelsManifestETagMatches(c.GetHeader("If-None-Match"), filtered.ETag)
		manifest = &filtered
	}
	if c.Param("model") != "" {
		writeRetrievedModel(c, manifest.Body)
		return
	}
	if manifest.ETag != "" {
		c.Header("ETag", manifest.ETag)
	}
	if manifest.NotModified {
		c.Status(http.StatusNotModified)
		c.Writer.WriteHeaderNow()
		return
	}
	c.Data(http.StatusOK, "application/json", manifest.Body)
}

// Both discovery endpoints consume the same final catalogue, after group/platform
// selection and allowlist filtering. Preserve every field on the selected entry.
func writeModelsListResponse(c *gin.Context, models any) {
	body, err := json.Marshal(gin.H{"object": "list", "data": models})
	if err != nil {
		writeOpenAIModelsError(c, http.StatusInternalServerError, "api_error", "Failed to encode model catalogue")
		return
	}
	catalog := &service.OpenAIModelsResponse{Body: body, ETag: service.CodexModelsManifestETag(body)}
	catalog.NotModified = service.CodexModelsManifestETagMatches(c.GetHeader("If-None-Match"), catalog.ETag)
	writeOpenAIModelsResponse(c, catalog)
}

func writeRetrievedModel(c *gin.Context, body []byte) {
	var catalog struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &catalog); err != nil {
		writeOpenAIModelsError(c, http.StatusBadGateway, "upstream_error", "Invalid model catalogue")
		return
	}
	modelID := c.Param("model")
	for _, raw := range catalog.Data {
		var model map[string]json.RawMessage
		if err := json.Unmarshal(raw, &model); err != nil {
			writeOpenAIModelsError(c, http.StatusBadGateway, "upstream_error", "Invalid model catalogue entry")
			return
		}
		var id string
		if err := json.Unmarshal(model["id"], &id); err != nil {
			writeOpenAIModelsError(c, http.StatusBadGateway, "upstream_error", "Invalid model catalogue ID")
			return
		}
		if id == modelID {
			c.Data(http.StatusOK, "application/json", raw)
			return
		}
	}
	c.JSON(http.StatusNotFound, gin.H{"error": gin.H{
		"type": "invalid_request_error", "code": "model_not_found", "param": "model",
		"message": fmt.Sprintf("Model %q does not exist or is not available for this group", modelID),
	}})
}
