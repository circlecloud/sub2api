package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func (h *GatewayHandler) pinnedOpenAIModels(c *gin.Context, group *service.Group) {
	if c.Request.Context().Err() != nil {
		return
	}
	if h.openAIGatewayService == nil {
		writeOpenAIModelsError(c, http.StatusInternalServerError, "api_error", "OpenAI model discovery is not configured")
		return
	}
	etag := c.GetHeader("If-None-Match")
	if c.Param("model") != "" {
		etag = "" // A collection ETag cannot validate a single-model representation.
	}
	response, account, err := h.openAIGatewayService.FetchPinnedOpenAIModelsList(
		c.Request.Context(), group, h.maxAccountSwitches, etag,
	)
	if c.Request.Context().Err() != nil {
		return
	}
	if err != nil {
		if errors.Is(err, service.ErrNoPinnedCodexModelsAccounts) {
			writeOpenAIModelsError(c, http.StatusServiceUnavailable, "upstream_error", "No available OpenAI model discovery accounts")
			return
		}
		writeOpenAIModelsError(c, infraerrors.Code(err), "upstream_error", infraerrors.Message(err))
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
	response := gin.H{"object": "list", "data": models}
	if c.Param("model") == "" {
		c.JSON(http.StatusOK, response)
		return
	}
	body, err := json.Marshal(response)
	if err != nil {
		writeOpenAIModelsError(c, http.StatusInternalServerError, "api_error", "Failed to encode model catalogue")
		return
	}
	writeRetrievedModel(c, body)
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
