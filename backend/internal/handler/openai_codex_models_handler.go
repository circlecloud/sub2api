package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// CodexModels serves group-specific upstream metadata with local discovery when
// no discovery account is available. Real upstream errors remain errors.
func (h *OpenAIGatewayHandler) CodexModels(c *gin.Context) {
	if c.Request.Context().Err() != nil {
		return
	}
	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	if !ok || apiKey == nil || apiKey.Group == nil {
		h.errorResponse(c, http.StatusUnauthorized, "invalid_request_error", "API key group is required")
		return
	}
	groups := modelRouteGroupsFromContext(c, apiKey)
	if groups == nil {
		groups = []*service.Group{apiKey.Group}
	}
	manifests := make([]*service.OpenAIModelsResponse, 0, len(groups))
	for _, group := range groups {
		manifest, err := h.codexModelsForGroup(c, group)
		if c.Request.Context().Err() != nil {
			return
		}
		if err != nil {
			h.errorResponse(c, infraerrors.Code(err), "upstream_error", infraerrors.Message(err))
			return
		}
		manifests = append(manifests, manifest)
	}
	response, err := mergeCodexModelsResponses(manifests, c.GetHeader("If-None-Match"))
	if c.Request.Context().Err() != nil {
		return
	}
	if err != nil {
		h.errorResponse(c, http.StatusInternalServerError, "api_error", "Failed to build Codex models manifest")
		return
	}
	writeCodexModelsResponse(c, h.gatewayService, apiKey, groups, response)
}

func (h *OpenAIGatewayHandler) codexModelsForGroup(c *gin.Context, group *service.Group) (*service.OpenAIModelsResponse, error) {
	if group.Platform != service.PlatformOpenAI && group.Platform != service.PlatformComposite {
		return nil, infraerrors.New(http.StatusNotFound, "not_found_error", "Codex models manifest is only available for OpenAI and Composite groups")
	}
	ctx := c.Request.Context()
	var lastUpstreamErr error
	if group.Platform == service.PlatformOpenAI && group.CodexModelsManifestConfig.Enabled {
		manifest, account, err := h.gatewayService.FetchPinnedCodexModelsManifest(ctx, group, c.Query("client_version"))
		if err == nil {
			if account != nil {
				setOpsSelectedAccount(c, account.ID, account.Platform)
			}
			if err := h.gatewayService.MergeGroupConfiguredCodexModels(ctx, group, manifest, ""); err != nil {
				return nil, err
			}
			return manifest, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !group.CodexModelsManifestConfig.FallbackToScheduler {
			if noModelDiscoveryAccounts(err) {
				return h.gatewayService.BuildLocalCodexModelsManifest(ctx, group, "")
			}
			return nil, err
		}
		if !noModelDiscoveryAccounts(err) {
			lastUpstreamErr = err
		}
	}
	if !group.CodexModelsManifestConfig.Enabled {
		manifest, configured, err := h.gatewayService.BuildGroupConfiguredCodexModelsManifest(ctx, group, "")
		if err != nil {
			return nil, err
		}
		if configured {
			return manifest, nil
		}
	}
	maxSwitches := h.maxAccountSwitches
	if maxSwitches <= 0 {
		maxSwitches = 3
	}
	failed := make(map[int64]struct{})
	for switches := 0; ; switches++ {
		account, err := h.gatewayService.SelectAccountForModelWithExclusions(ctx, &group.ID, "", "", failed)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if lastUpstreamErr != nil {
				return nil, lastUpstreamErr
			}
			if noModelDiscoveryAccounts(err) {
				return h.gatewayService.BuildLocalCodexModelsManifest(ctx, group, "")
			}
			return nil, err
		}
		setOpsSelectedAccount(c, account.ID, account.Platform)
		if account.IsOpenAISiwc() {
			return h.gatewayService.FetchSIWCClientModelsManifest(ctx, account, group)
		}
		// Fetch the source manifest before applying the group's model policy and client ETag.
		manifest, err := h.gatewayService.FetchCodexModelsManifest(ctx, account, c.Query("client_version"), "")
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if service.IsRetryableCodexModelsManifestError(err) && switches < maxSwitches {
				failed[account.ID] = struct{}{}
				lastUpstreamErr = err
				continue
			}
			return nil, err
		}
		if err := h.gatewayService.CompleteAPIKeyCodexModelsManifestForClient(manifest, account); err != nil {
			return nil, err
		}
		if err := h.gatewayService.ApplyCodexModelsPolicy(ctx, manifest, account, group); err != nil {
			return nil, err
		}
		if err := h.gatewayService.MergeGroupConfiguredCodexModels(ctx, group, manifest, ""); err != nil {
			return nil, err
		}
		return manifest, nil
	}
}

func mergeCodexModelsResponses(manifests []*service.OpenAIModelsResponse, ifNoneMatch string) (*service.OpenAIModelsResponse, error) {
	if len(manifests) == 1 {
		response := *manifests[0]
		if response.ETag == "" {
			response.ETag = service.CodexModelsManifestETag(response.Body)
		}
		response.NotModified = service.CodexModelsManifestETagMatches(ifNoneMatch, response.ETag)
		return &response, nil
	}
	bodies := make([][]byte, 0, len(manifests))
	for _, manifest := range manifests {
		bodies = append(bodies, manifest.Body)
	}
	return mergeModelDiscoveryResponses(bodies, true, ifNoneMatch)
}

func writeCodexModelsResponse(c *gin.Context, gateway *service.OpenAIGatewayService, apiKey *service.APIKey, groups []*service.Group, manifest *service.OpenAIModelsResponse) {
	// Only the ordinary single-group representation has an ETag shared by all clients in that group.
	groupID := apiKey.SharedCodexModelsETagGroupID()
	forcedPlatform, _ := middleware2.GetForcePlatformFromContext(c)
	if gateway != nil && c.Param("model") == "" && groupID > 0 && len(groups) == 1 &&
		groups[0].ID == groupID && groups[0].Platform == service.PlatformOpenAI &&
		(forcedPlatform == "" || forcedPlatform == service.PlatformOpenAI) {
		gateway.RecordCodexModelsManifestETag(groupID, manifest)
	}
	writeOpenAIModelsResponse(c, manifest)
}
