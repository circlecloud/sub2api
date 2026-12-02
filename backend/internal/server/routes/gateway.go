package routes

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/requestmodel"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// openAIFilesRequestBodyLimitBytes applies only to /v1/files: OpenAI's 512MB
// single-file limit plus 1MB multipart framing/metadata overhead.
const openAIFilesRequestBodyLimitBytes int64 = (512 << 20) + (1 << 20)

func requestBodyLimitExcept(maxBytes int64, skip func(*gin.Context) bool, budgets ...*pkghttputil.BodyMemoryBudget) gin.HandlerFunc {
	bodyLimit := middleware.RequestBodyLimit(maxBytes, budgets...)
	return func(c *gin.Context) {
		if skip != nil && skip(c) {
			// 上传路由只豁免通用大小上限，后续中间件读体前仍须挂载共享预算。
			if len(budgets) > 0 {
				ctx, release := pkghttputil.WithRequestBodyMemoryBudget(c.Request.Context(), budgets[0])
				defer release()
				c.Request = c.Request.WithContext(ctx)
			}
			c.Next()
			return
		}
		bodyLimit(c)
	}
}

func isStandardOpenAIFilesUploadRoute(c *gin.Context) bool {
	if c == nil || c.Request == nil || c.Request.URL == nil {
		return false
	}
	return c.Request.Method == http.MethodPost && c.Request.URL.Path == "/v1/files"
}

// RegisterGatewayRoutes 注册 API 网关路由（Claude/OpenAI/Gemini 兼容）
func RegisterGatewayRoutes(
	r *gin.Engine,
	h *handler.Handlers,
	apiKeyAuth middleware.APIKeyAuthMiddleware,
	apiKeyService *service.APIKeyService,
	subscriptionService *service.SubscriptionService,
	opsService *service.OpsService,
	settingService *service.SettingService,
	compositeResolver *service.CompositeRouteResolver,
	cfg *config.Config,
	wrapExcelObservation ...func(gin.HandlerFunc) gin.HandlerFunc,
) {
	bodyMemoryBudget := pkghttputil.NewBodyMemoryBudget(cfg.Gateway.RequestBodyMemoryBudgetBytes)
	bodyLimit := middleware.RequestBodyLimit(cfg.Gateway.MaxBodySize, bodyMemoryBudget)
	textBodyLimit := middleware.RequestBodyLimit(cfg.Gateway.TextMaxBodySize, bodyMemoryBudget)
	filesBodyLimit := middleware.RequestBodyLimit(openAIFilesRequestBodyLimitBytes, bodyMemoryBudget)
	// 分组链上的中间件（白名单、字段歧义检查、合成路由）会在 handler 之前读完
	// 请求体，路由级的上限来不及生效；文本与文件上传的上限必须在分组层按路由选择。
	textBodyRoutes := map[string]bool{
		"/v1/systemone":                   true,
		"/v1/alpha/search":                true,
		"/v1/embeddings":                  true,
		"/backend-api/codex/alpha/search": true,
	}
	groupBodyLimit := func(c *gin.Context) {
		if isStandardOpenAIFilesUploadRoute(c) {
			filesBodyLimit(c)
			return
		}
		if textBodyRoutes[c.FullPath()] {
			textBodyLimit(c)
			return
		}
		bodyLimit(c)
	}
	clientRequestID := middleware.ClientRequestID()
	opsErrorLogger := handler.OpsErrorLoggerMiddleware(opsService)
	endpointNorm := handler.InboundEndpointMiddleware()
	compositeTarget := compositeTargetPlatformMiddleware(compositeResolver)
	compositeGeminiTarget := compositeGeminiTargetPlatformMiddleware(compositeResolver)

	// 未分组 Key 拦截中间件（按协议格式区分错误响应）
	requireGroupAnthropic := middleware.RequireGroupAssignment(settingService, middleware.AnthropicErrorWriter)
	requireGroupGoogle := middleware.RequireGroupAssignment(settingService, middleware.GoogleErrorWriter)

	// 分组级模型白名单准入：在 apiKeyAuth 之后、compositeTarget 之前，
	// 保证校验发生在合成路由改写与调度之前，且只看客户端书写的模型名。
	groupModelAllowlist := middleware.GroupModelAllowlist()
	jsonBodyGuard := middleware.GatewayJSONBodyGuard(cfg.Gateway.MaxBodySize, cfg.Gateway.TextMaxBodySize, h.OpenAIGateway.HasExcelDashboardCandidate)

	// 请求体字段歧义拒绝：同名字段重复且取值不一致（如两个不同的 model）时，
	// 计费读到的值和实际转发的值会分叉。对所有分组生效，紧跟在白名单准入之后、
	// 合成路由改写之前，白名单的拒绝响应保持不变。
	rejectConflictingFields := middleware.RejectConflictingRequestFields()

	if len(wrapExcelObservation) > 0 && wrapExcelObservation[0] != nil {
		jsonBodyGuard = excelDashboardCandidates(wrapExcelObservation[0], jsonBodyGuard, settingService)
	}

	isOpenAIResponsesCompatibleGatewayPlatform := func(c *gin.Context) bool {
		platform := getGroupPlatform(c)
		return platform == service.PlatformKiro || domain.UsesOpenAIGateway(platform)
	}
	isOpenAIMessagesCompatibleGatewayPlatform := func(c *gin.Context) bool {
		return domain.UsesOpenAIGateway(getGroupPlatform(c))
	}
	countTokensHandler := func(c *gin.Context) {
		preferRouteGroupForRequestModel(c, h.Gateway)
		if c.IsAborted() {
			return
		}
		switch platform := getGroupPlatform(c); {
		case platform == service.PlatformGrok:
			h.OpenAIGateway.GrokCountTokens(c)
		case platform == service.PlatformKiro:
			service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalFeatureGate)
			c.JSON(http.StatusNotFound, gin.H{
				"type": "error",
				"error": gin.H{
					"type":    "not_found_error",
					"message": "Token counting is not supported for this platform",
				},
			})
		case domain.UsesOpenAIGateway(platform):
			h.OpenAIGateway.CountTokens(c)
		default:
			h.Gateway.CountTokens(c)
		}
	}
	// /v1/messages and its bare /messages alias: auto-route based on group platform
	messagesHandler := func(c *gin.Context) {
		preferRouteGroupForRequestModel(c, h.Gateway)
		if c.IsAborted() {
			return
		}
		handler.DispatchCompositePlatform(c, compositeResolver, func(c *gin.Context) {
			if isOpenAIMessagesCompatibleGatewayPlatform(c) {
				h.OpenAIGateway.Messages(c)
				return
			}
			h.Gateway.Messages(c)
		})
	}
	responsesHandler := func(c *gin.Context) {
		preferRouteGroupForRequestModel(c, h.Gateway)
		if c.IsAborted() {
			return
		}
		handler.DispatchCompositePlatform(c, compositeResolver, func(c *gin.Context) {
			if isOpenAIResponsesCompatibleGatewayPlatform(c) {
				h.OpenAIGateway.Responses(c)
				return
			}
			h.Gateway.Responses(c)
		})
	}
	chatCompletionsHandler := func(c *gin.Context) {
		preferRouteGroupForRequestModel(c, h.Gateway)
		if c.IsAborted() {
			return
		}
		handler.DispatchCompositePlatform(c, compositeResolver, func(c *gin.Context) {
			if isOpenAIResponsesCompatibleGatewayPlatform(c) {
				h.OpenAIGateway.ChatCompletions(c)
				return
			}
			h.Gateway.ChatCompletions(c)
		})
	}
	geminiGenerationHandler := func(c *gin.Context) {
		handler.DispatchCompositePlatform(c, compositeResolver, h.Gateway.GeminiV1BetaModels)
	}
	codexModelsHandler := func(c *gin.Context) {
		dispatchCodexModelsGateway(c, h.OpenAIGateway.CodexModels, h.Gateway.CodexModels)
	}
	modelsHandler := func(c *gin.Context) {
		if c.Query("client_version") != "" {
			codexModelsHandler(c)
			return
		}
		h.Gateway.Models(c)
	}
	isOpenAIOnlyEndpointGatewayPlatform := func(c *gin.Context) bool {
		return getGroupPlatform(c) == service.PlatformOpenAI
	}
	writeImagesUnsupported := func(c *gin.Context) {
		service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalFeatureGate)
		c.JSON(http.StatusNotFound, gin.H{
			"error": gin.H{
				"type":    "not_found_error",
				"message": "Images API is not supported for this platform",
			},
		})
	}
	imagesHandler := func(c *gin.Context) {
		switch getGroupPlatform(c) {
		case service.PlatformOpenAI:
			h.OpenAIGateway.Images(c)
		case service.PlatformGrok:
			h.OpenAIGateway.GrokImages(c)
		default:
			writeImagesUnsupported(c)
		}
	}
	asyncImagesHandler := func(c *gin.Context) {
		preferRouteGroupForOpenAIImagesRequest(c, h.Gateway)
		if c.IsAborted() {
			return
		}
		h.AsyncImage.Submit(c)
	}
	imagesPreuploadsHandler := func(c *gin.Context) {
		if getGroupPlatform(c) != service.PlatformOpenAI {
			service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalFeatureGate)
			c.JSON(http.StatusNotFound, gin.H{
				"error": gin.H{
					"type":    "not_found_error",
					"message": "Images API is not supported for this platform",
				},
			})
			return
		}
		h.OpenAIGateway.ImagesPreuploads(c)
	}
	videoGenerationHandler := func(c *gin.Context) {
		// Video status/content lookups below already allow Composite groups; keep
		// task creation aligned so composite keys that route to Grok accounts can
		// submit video generation jobs.
		if platform := getGroupPlatform(c); platform == service.PlatformGrok || platform == service.PlatformComposite {
			h.OpenAIGateway.GrokVideoGeneration(c)
			return
		}
		service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalFeatureGate)
		c.JSON(http.StatusNotFound, gin.H{
			"error": gin.H{
				"type":    "not_found_error",
				"message": "Videos API is not supported for this platform",
			},
		})
	}
	videoStatusHandler := func(c *gin.Context) {
		// Video status requests do not carry a model, so composite groups cannot
		// be resolved by compositeTargetPlatformMiddleware. Route them through
		// the Grok handler and let scheduler/account selection enforce capacity.
		if getGroupPlatform(c) == service.PlatformGrok || getGroupPlatform(c) == service.PlatformComposite {
			h.OpenAIGateway.GrokVideoStatus(c)
			return
		}
		service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalFeatureGate)
		c.JSON(http.StatusNotFound, gin.H{
			"error": gin.H{
				"type":    "not_found_error",
				"message": "Videos API is not supported for this platform",
			},
		})
	}
	videoContentHandler := func(c *gin.Context) {
		// Video content requests do not carry a model, so composite groups cannot
		// be resolved by compositeTargetPlatformMiddleware. Route them through
		// the Grok handler just like video status lookups.
		if getGroupPlatform(c) == service.PlatformGrok || getGroupPlatform(c) == service.PlatformComposite {
			h.OpenAIGateway.GrokVideoContent(c)
			return
		}
		service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalFeatureGate)
		c.JSON(http.StatusNotFound, gin.H{
			"error": gin.H{
				"type":    "not_found_error",
				"message": "Videos API is not supported for this platform",
			},
		})
	}
	videoEditHandler := func(c *gin.Context) {
		if getGroupPlatform(c) == service.PlatformGrok {
			h.OpenAIGateway.GrokVideoEdit(c)
			return
		}
		service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalFeatureGate)
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"type": "not_found_error", "message": "Videos API is not supported for this platform"}})
	}
	videoExtensionHandler := func(c *gin.Context) {
		if getGroupPlatform(c) == service.PlatformGrok {
			h.OpenAIGateway.GrokVideoExtension(c)
			return
		}
		service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalFeatureGate)
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"type": "not_found_error", "message": "Videos API is not supported for this platform"}})
	}
	// /responses/*subpath 的子路径会被转发到上游同名端点之后，因此在入口就拒掉
	// 不可转发的子路径，不让它进入调度与转发流程。可转发的判定见
	// service.IsForwardableOpenAIResponsesRequestPath 及 upstream_path_guard.go。
	guardResponsesSubpath := func(next gin.HandlerFunc) gin.HandlerFunc {
		return func(c *gin.Context) {
			if !service.IsForwardableOpenAIResponsesRequestPath(c) {
				service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalPolicyDenied)
				c.AbortWithStatusJSON(http.StatusNotFound, gin.H{
					"error": gin.H{
						"type":    "not_found_error",
						"message": "Unsupported responses subpath",
					},
				})
				return
			}
			if service.IsOpenAIResponsesInputTokensRequestPath(c) && isOpenAIResponsesCompatibleGatewayPlatform(c) {
				h.OpenAIGateway.ResponsesInputTokens(c)
				return
			}
			next(c)
		}
	}
	liveCreateHandler := func(c *gin.Context) {
		preferRouteGroupForOpenAILiveRequest(c, h.Gateway)
		if c.IsAborted() {
			return
		}
		if !middleware.EnforceSelectedBillingGroupModelAllowlist(c) {
			return
		}
		h.OpenAIGateway.Live(c)
	}
	liveSidebandHandler := func(c *gin.Context) {
		preferRouteGroupForOpenAILiveSideband(c, h.OpenAIGateway)
		if !middleware.EnforceSelectedBillingGroupModelAllowlist(c) {
			return
		}
		h.OpenAIGateway.LiveSideband(c)
	}
	// API网关（Claude API兼容）
	gateway := r.Group("/v1")
	gateway.Use(groupBodyLimit)
	gateway.Use(clientRequestID)
	gateway.Use(opsErrorLogger)
	gateway.Use(endpointNorm)
	gateway.Use(gin.HandlerFunc(apiKeyAuth))
	gateway.GET("/sub2api/billing", h.Gateway.KeyBillingInfo)
	gateway.Use(jsonBodyGuard)
	gateway.Use(groupModelAllowlist)
	gateway.Use(rejectConflictingFields)
	gateway.Use(compositeTarget)
	gateway.Use(requireGroupAnthropic)
	{
		openAIWebBackendOnly := func(featureName string, next gin.HandlerFunc) gin.HandlerFunc {
			return func(c *gin.Context) {
				preferRouteGroupForPlatform(c, service.PlatformOpenAI)
				if getGroupPlatform(c) != service.PlatformOpenAI {
					service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalFeatureGate)
					c.JSON(http.StatusNotFound, gin.H{
						"error": gin.H{
							"type":    "not_found_error",
							"message": featureName + " is not supported for this platform",
						},
					})
					return
				}
				next(c)
			}
		}
		gateway.POST("/search", openAIWebBackendOnly("Search API", h.OpenAIGateway.Search))
		gateway.POST("/ppt/generations", openAIWebBackendOnly("PPT generations API", h.OpenAIGateway.PPTGenerations))
		gateway.POST("/psd/generations", openAIWebBackendOnly("PSD generations API", h.OpenAIGateway.PSDGenerations))
		gateway.GET("/editable-file-tasks", openAIWebBackendOnly("Editable file tasks API", h.OpenAIGateway.EditableFileTasks))

		// /v1/messages: auto-route based on group platform
		gateway.POST("/messages", messagesHandler)
		// System One carries only JSON text; groupBodyLimit applies the text body limit.
		gateway.POST("/systemone", h.Gateway.SystemOne)
		// /v1/messages/count_tokens: OpenAI bridges upstream, Grok estimates
		// locally, Kiro returns an Anthropic-compatible unsupported response,
		// and other Anthropic-compatible platforms retain their existing path.
		gateway.POST("/messages/count_tokens", countTokensHandler)
		// Codex CLI / Codex app refresh their model picker from the provider's
		// /models endpoint with a client_version query and expect the ChatGPT
		// Codex manifest format; other clients keep the OpenAI-style list.
		gateway.GET("/models", modelsHandler)
		// Single-model discovery never selects the Codex client_version manifest.
		gateway.GET("/models/:model", h.Gateway.Models)
		gateway.GET("/usage", h.Gateway.Usage)
		gateway.POST("/live", liveCreateHandler)
		gateway.GET("/live/:call_id", liveSidebandHandler)
		// OpenAI Responses API: auto-route based on group platform
		gateway.POST("/responses", responsesHandler)
		gateway.POST("/responses/*subpath", guardResponsesSubpath(responsesHandler))
		gateway.POST("/alpha/search", h.OpenAIGateway.AlphaSearch)
		gateway.GET("/responses", func(c *gin.Context) {
			h.OpenAIGateway.ResponsesWebSocket(c)
		})
		// OpenAI Chat Completions API: auto-route based on group platform
		gateway.POST("/chat/completions", chatCompletionsHandler)
		gateway.POST("/embeddings", func(c *gin.Context) {
			preferRouteGroupForPlatform(c, service.PlatformOpenAI)
			if !isOpenAIOnlyEndpointGatewayPlatform(c) {
				service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalFeatureGate)
				c.JSON(http.StatusNotFound, gin.H{
					"error": gin.H{
						"type":    "not_found_error",
						"message": "Embeddings API is not supported for this platform",
					},
				})
				return
			}
			h.OpenAIGateway.Embeddings(c)
		})
		gateway.POST("/files", filesBodyLimit, func(c *gin.Context) {
			preferRouteGroupForPlatform(c, service.PlatformOpenAI)
			if getGroupPlatform(c) != service.PlatformOpenAI {
				service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalFeatureGate)
				c.JSON(http.StatusNotFound, gin.H{
					"error": gin.H{
						"type":    "not_found_error",
						"message": "Files API is not supported for this platform",
					},
				})
				return
			}
			h.OpenAIGateway.Files(c)
		})
		gateway.POST("/images/generations", func(c *gin.Context) {
			preferRouteGroupForOpenAIImagesRequest(c, h.Gateway)
			if c.IsAborted() {
				return
			}
			imagesHandler(c)
		})
		gateway.POST("/images/edits", func(c *gin.Context) {
			preferRouteGroupForOpenAIImagesRequest(c, h.Gateway)
			if c.IsAborted() {
				return
			}
			imagesHandler(c)
		})
		gateway.POST("/images/generations/async", asyncImagesHandler)
		gateway.POST("/images/edits/async", asyncImagesHandler)
		gateway.GET("/images/tasks/:task_id", h.AsyncImage.Get)
		gateway.POST("/images/preuploads", func(c *gin.Context) {
			preferRouteGroupForRequestModel(c, h.Gateway)
			if c.IsAborted() {
				return
			}
			imagesPreuploadsHandler(c)
		})
		gateway.POST("/images/batches", h.BatchImage.Submit)
		gateway.GET("/images/batches", h.BatchImage.List)
		gateway.GET("/images/batches/models", h.BatchImage.Models)
		gateway.GET("/images/batches/:id", h.BatchImage.Get)
		gateway.GET("/images/batches/:id/items", h.BatchImage.Items)
		gateway.GET("/images/batches/:id/items/:custom_id/content", h.BatchImage.ItemContent)
		gateway.GET("/images/batches/:id/download", h.BatchImage.Download)
		gateway.POST("/images/batches/:id/cancel", h.BatchImage.Cancel)
		gateway.DELETE("/images/batches/:id", h.BatchImage.DeleteRecord)
		gateway.DELETE("/images/batches/:id/outputs", h.BatchImage.DeleteOutputs)
		// OpenAI-compatible clients may create through /videos; xAI receives the
		// canonical /videos/generations route inside the Grok media forwarder.
		gateway.POST("/videos", videoGenerationHandler)
		gateway.POST("/videos/generations", videoGenerationHandler)
		gateway.POST("/videos/edits", videoEditHandler)
		gateway.POST("/videos/extensions", videoExtensionHandler)
		gateway.GET("/videos/generations/:request_id/content", videoContentHandler)
		gateway.GET("/videos/edits/:request_id/content", videoContentHandler)
		gateway.GET("/videos/extensions/:request_id/content", videoContentHandler)
		gateway.GET("/videos/generations/:request_id", videoStatusHandler)
		gateway.GET("/videos/edits/:request_id", videoStatusHandler)
		gateway.GET("/videos/extensions/:request_id", videoStatusHandler)
		gateway.GET("/videos/:request_id", videoStatusHandler)
		gateway.GET("/videos/:request_id/content", videoContentHandler)

		// xAI Voice APIs (Grok platform only): HTTP TTS/STT + Realtime WS.
		// Not part of the creation-center product surface — gateway relay only.
		voiceHandler := func(endpoint string) gin.HandlerFunc {
			return func(c *gin.Context) {
				if getGroupPlatform(c) != service.PlatformGrok {
					service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalFeatureGate)
					c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"type": "not_found_error", "message": "Voice API is not supported for this platform"}})
					return
				}
				h.OpenAIGateway.GrokVoice(c, endpoint)
			}
		}
		gateway.POST("/tts", voiceHandler("tts"))
		gateway.POST("/stt", voiceHandler("stt"))
		gateway.POST("/custom-voices", voiceHandler("custom-voices"))
		customVoicePathHandler := func(c *gin.Context) {
			if getGroupPlatform(c) != service.PlatformGrok {
				service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalFeatureGate)
				c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"type": "not_found_error", "message": "Voice API is not supported for this platform"}})
				return
			}
			h.OpenAIGateway.GrokVoice(c, grokCustomVoiceEndpoint(c))
		}
		gateway.GET("/custom-voices", voiceHandler("custom-voices"))
		gateway.GET("/custom-voices/:voice_id/audio", customVoicePathHandler)
		gateway.GET("/custom-voices/:voice_id", customVoicePathHandler)
		gateway.PATCH("/custom-voices/:voice_id", customVoicePathHandler)
		gateway.DELETE("/custom-voices/:voice_id", customVoicePathHandler)
		gateway.GET("/realtime", func(c *gin.Context) {
			if getGroupPlatform(c) != service.PlatformGrok {
				service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalFeatureGate)
				c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"type": "not_found_error", "message": "Realtime API is not supported for this platform"}})
				return
			}
			h.OpenAIGateway.GrokRealtime(c)
		})
		gateway.POST("/web_search", func(c *gin.Context) {
			if getGroupPlatform(c) != service.PlatformGrok {
				service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalFeatureGate)
				c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"type": "not_found_error", "message": "Web Search API is not supported for this platform"}})
				return
			}
			h.Gateway.WebSearch(c)
		})
		gateway.POST("/x_search", func(c *gin.Context) {
			if getGroupPlatform(c) != service.PlatformGrok {
				service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalFeatureGate)
				c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"type": "not_found_error", "message": "X Search API is not supported for this platform"}})
				return
			}
			h.Gateway.XSearch(c)
		})
	}

	r.GET("/files/*file_path", h.OpenAIGateway.EditableFileDownload)

	// Gemini 原生 API 兼容层（Gemini SDK/CLI 直连）
	gemini := r.Group("/v1beta")
	gemini.Use(bodyLimit)
	gemini.Use(clientRequestID)
	gemini.Use(opsErrorLogger)
	gemini.Use(endpointNorm)
	gemini.Use(middleware.APIKeyAuthWithSubscriptionGoogle(apiKeyService, subscriptionService, cfg))
	gemini.Use(jsonBodyGuard)
	gemini.Use(geminiModelsGroupMiddleware(compositeResolver))
	gemini.Use(geminiCachedContentsGroupMiddleware(h.Gateway))
	gemini.Use(groupModelAllowlist)
	gemini.Use(rejectConflictingFields)
	gemini.Use(compositeGeminiTarget)
	gemini.Use(requireGroupGoogle)
	{
		gemini.GET("/models", h.Gateway.GeminiV1BetaListModels)
		gemini.GET("/models/:model", h.Gateway.GeminiV1BetaGetModel)
		// Gin treats ":" as a param marker, but Gemini uses "{model}:{action}" in the same segment.
		gemini.POST("/models/*modelAction", geminiGenerationHandler)
		// 显式上下文缓存：网关自管资源 ID 与账号绑定，list/get 只读本地记录。
		gemini.POST("/cachedContents", h.Gateway.GeminiCachedContentsCreate)
		gemini.GET("/cachedContents", h.Gateway.GeminiCachedContentsList)
		gemini.GET("/cachedContents/:cacheID", h.Gateway.GeminiCachedContentsGet)
		gemini.PATCH("/cachedContents/:cacheID", h.Gateway.GeminiCachedContentsPatch)
		gemini.DELETE("/cachedContents/:cacheID", h.Gateway.GeminiCachedContentsDelete)
	}

	// 根路径 Responses 别名与 /v1 使用相同的 terminal dispatcher。
	// 根路径别名共用中间件链：白名单准入在 apiKeyAuth 之后、compositeTarget
	// 之前，避免逐条路由手工维护链导致漏挂。
	rootRoute := func(method, path string, limit gin.HandlerFunc, handler gin.HandlerFunc) {
		r.Handle(method, path, limit, clientRequestID, opsErrorLogger, endpointNorm, gin.HandlerFunc(apiKeyAuth), jsonBodyGuard, groupModelAllowlist, rejectConflictingFields, compositeTarget, requireGroupAnthropic, handler)
	}
	for _, prefix := range []string{"/api/v3", "/v3", "/v1", ""} {
		rootRoute(http.MethodPost, prefix+"/contents/generations/tasks", bodyLimit, h.OpenAIGateway.SeedanceTasks)
		rootRoute(http.MethodGet, prefix+"/contents/generations/tasks/:task_id", bodyLimit, h.OpenAIGateway.SeedanceTasks)
		rootRoute(http.MethodDelete, prefix+"/contents/generations/tasks/:task_id", bodyLimit, h.OpenAIGateway.SeedanceTasks)
	}
	rootRoute(http.MethodPost, "/responses", bodyLimit, responsesHandler)
	rootRoute(http.MethodPost, "/responses/*subpath", bodyLimit, guardResponsesSubpath(responsesHandler))
	rootRoute(http.MethodPost, "/alpha/search", textBodyLimit, h.OpenAIGateway.AlphaSearch)
	rootRoute(http.MethodGet, "/responses", bodyLimit, func(c *gin.Context) {
		h.OpenAIGateway.ResponsesWebSocket(c)
	})
	rootRoute(http.MethodGet, "/models", bodyLimit, modelsHandler)
	rootRoute(http.MethodGet, "/models/:model", bodyLimit, h.Gateway.Models)
	rootRoute(http.MethodPost, "/messages", bodyLimit, messagesHandler)
	rootRoute(http.MethodPost, "/messages/count_tokens", bodyLimit, countTokensHandler)
	codexDirect := r.Group("/backend-api/codex")
	codexDirect.Use(groupBodyLimit, clientRequestID, opsErrorLogger, endpointNorm, gin.HandlerFunc(apiKeyAuth), jsonBodyGuard, groupModelAllowlist, rejectConflictingFields, compositeTarget, requireGroupAnthropic)
	{
		codexDirect.POST("/realtime/calls", liveCreateHandler)
		codexDirect.GET("/:call_id", liveSidebandHandler)
		codexDirect.POST("/responses", responsesHandler)
		codexDirect.POST("/responses/*subpath", guardResponsesSubpath(responsesHandler))
		codexDirect.POST("/alpha/search", h.OpenAIGateway.AlphaSearch)
		codexDirect.GET("/responses", func(c *gin.Context) {
			h.OpenAIGateway.ResponsesWebSocket(c)
		})
		codexDirect.GET("/models", codexModelsHandler)
	}
	// OpenAI Chat Completions API（不带v1前缀的别名）— auto-route based on group platform
	rootRoute(http.MethodPost, "/chat/completions", bodyLimit, chatCompletionsHandler)
	rootRoute(http.MethodPost, "/embeddings", textBodyLimit, func(c *gin.Context) {
		preferRouteGroupForPlatform(c, service.PlatformOpenAI)
		preferRouteGroupForRequestModel(c, h.Gateway)
		if c.IsAborted() {
			return
		}
		if !isOpenAIOnlyEndpointGatewayPlatform(c) {
			service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalFeatureGate)
			c.JSON(http.StatusNotFound, gin.H{
				"error": gin.H{
					"type":    "not_found_error",
					"message": "Embeddings API is not supported for this platform",
				},
			})
			return
		}
		h.OpenAIGateway.Embeddings(c)
	})
	rootRoute(http.MethodPost, "/images/generations", bodyLimit, func(c *gin.Context) {
		preferRouteGroupForOpenAIImagesRequest(c, h.Gateway)
		if c.IsAborted() {
			return
		}
		imagesHandler(c)
	})
	rootRoute(http.MethodPost, "/images/edits", bodyLimit, func(c *gin.Context) {
		preferRouteGroupForOpenAIImagesRequest(c, h.Gateway)
		if c.IsAborted() {
			return
		}
		imagesHandler(c)
	})
	rootRoute(http.MethodPost, "/images/generations/async", bodyLimit, asyncImagesHandler)
	rootRoute(http.MethodPost, "/images/edits/async", bodyLimit, asyncImagesHandler)
	rootRoute(http.MethodGet, "/images/tasks/:task_id", bodyLimit, h.AsyncImage.Get)
	rootRoute(http.MethodPost, "/images/preuploads", bodyLimit, func(c *gin.Context) {
		preferRouteGroupForRequestModel(c, h.Gateway)
		if c.IsAborted() {
			return
		}
		imagesPreuploadsHandler(c)
	})
	rootRoute(http.MethodPost, "/videos", bodyLimit, videoGenerationHandler)
	rootRoute(http.MethodPost, "/videos/generations", bodyLimit, videoGenerationHandler)
	rootRoute(http.MethodPost, "/videos/edits", bodyLimit, videoEditHandler)
	rootRoute(http.MethodPost, "/videos/extensions", bodyLimit, videoExtensionHandler)
	rootRoute(http.MethodGet, "/videos/generations/:request_id/content", bodyLimit, videoContentHandler)
	rootRoute(http.MethodGet, "/videos/edits/:request_id/content", bodyLimit, videoContentHandler)
	rootRoute(http.MethodGet, "/videos/extensions/:request_id/content", bodyLimit, videoContentHandler)
	rootRoute(http.MethodGet, "/videos/generations/:request_id", bodyLimit, videoStatusHandler)
	rootRoute(http.MethodGet, "/videos/edits/:request_id", bodyLimit, videoStatusHandler)
	rootRoute(http.MethodGet, "/videos/extensions/:request_id", bodyLimit, videoStatusHandler)
	rootRoute(http.MethodGet, "/videos/:request_id", bodyLimit, videoStatusHandler)
	rootRoute(http.MethodGet, "/videos/:request_id/content", bodyLimit, videoContentHandler)

	rootVoiceHandler := func(endpoint string) gin.HandlerFunc {
		return func(c *gin.Context) {
			if getGroupPlatform(c) != service.PlatformGrok {
				service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalFeatureGate)
				c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"type": "not_found_error", "message": "Voice API is not supported for this platform"}})
				return
			}
			h.OpenAIGateway.GrokVoice(c, endpoint)
		}
	}
	rootRoute(http.MethodPost, "/tts", bodyLimit, rootVoiceHandler("tts"))
	rootRoute(http.MethodPost, "/stt", bodyLimit, rootVoiceHandler("stt"))
	rootRoute(http.MethodPost, "/custom-voices", bodyLimit, rootVoiceHandler("custom-voices"))
	rootCustomVoicePathHandler := func(c *gin.Context) {
		if getGroupPlatform(c) != service.PlatformGrok {
			service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalFeatureGate)
			c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"type": "not_found_error", "message": "Voice API is not supported for this platform"}})
			return
		}
		h.OpenAIGateway.GrokVoice(c, grokCustomVoiceEndpoint(c))
	}
	rootRoute(http.MethodGet, "/custom-voices", bodyLimit, rootVoiceHandler("custom-voices"))
	rootRoute(http.MethodGet, "/custom-voices/:voice_id/audio", bodyLimit, rootCustomVoicePathHandler)
	rootRoute(http.MethodGet, "/custom-voices/:voice_id", bodyLimit, rootCustomVoicePathHandler)
	rootRoute(http.MethodPatch, "/custom-voices/:voice_id", bodyLimit, rootCustomVoicePathHandler)
	rootRoute(http.MethodDelete, "/custom-voices/:voice_id", bodyLimit, rootCustomVoicePathHandler)
	rootRoute(http.MethodGet, "/realtime", bodyLimit, func(c *gin.Context) {
		if getGroupPlatform(c) != service.PlatformGrok {
			service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalFeatureGate)
			c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"type": "not_found_error", "message": "Realtime API is not supported for this platform"}})
			return
		}
		h.OpenAIGateway.GrokRealtime(c)
	})
	rootRoute(http.MethodPost, "/web_search", bodyLimit, func(c *gin.Context) {
		if getGroupPlatform(c) != service.PlatformGrok {
			service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalFeatureGate)
			c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"type": "not_found_error", "message": "Web Search API is not supported for this platform"}})
			return
		}
		h.Gateway.WebSearch(c)
	})
	rootRoute(http.MethodPost, "/x_search", bodyLimit, func(c *gin.Context) {
		if getGroupPlatform(c) != service.PlatformGrok {
			service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalFeatureGate)
			c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"type": "not_found_error", "message": "X Search API is not supported for this platform"}})
			return
		}
		h.Gateway.XSearch(c)
	})

	// Antigravity 模型列表
	r.GET("/antigravity/models", gin.HandlerFunc(apiKeyAuth), requireGroupAnthropic, h.Gateway.AntigravityModels)

	// Antigravity 专用路由（仅使用 antigravity 账户，不混合调度）
	antigravityV1 := r.Group("/antigravity/v1")
	antigravityV1.Use(bodyLimit)
	antigravityV1.Use(clientRequestID)
	antigravityV1.Use(opsErrorLogger)
	antigravityV1.Use(endpointNorm)
	antigravityV1.Use(middleware.ForcePlatform(service.PlatformAntigravity))
	antigravityV1.Use(gin.HandlerFunc(apiKeyAuth))
	antigravityV1.Use(jsonBodyGuard)
	antigravityV1.Use(groupModelAllowlist)
	antigravityV1.Use(rejectConflictingFields)
	antigravityV1.Use(requireGroupAnthropic)
	{
		antigravityV1.POST("/messages", h.Gateway.Messages)
		antigravityV1.POST("/messages/count_tokens", h.Gateway.CountTokens)
		antigravityV1.GET("/models", h.Gateway.AntigravityModels)
		antigravityV1.GET("/usage", h.Gateway.Usage)
	}

	antigravityV1Beta := r.Group("/antigravity/v1beta")
	antigravityV1Beta.Use(bodyLimit)
	antigravityV1Beta.Use(clientRequestID)
	antigravityV1Beta.Use(opsErrorLogger)
	antigravityV1Beta.Use(endpointNorm)
	antigravityV1Beta.Use(middleware.ForcePlatform(service.PlatformAntigravity))
	antigravityV1Beta.Use(middleware.APIKeyAuthWithSubscriptionGoogle(apiKeyService, subscriptionService, cfg))
	antigravityV1Beta.Use(jsonBodyGuard)
	antigravityV1Beta.Use(groupModelAllowlist)
	antigravityV1Beta.Use(rejectConflictingFields)
	antigravityV1Beta.Use(requireGroupGoogle)
	{
		antigravityV1Beta.GET("/models", h.Gateway.GeminiV1BetaListModels)
		antigravityV1Beta.GET("/models/:model", h.Gateway.GeminiV1BetaGetModel)
		antigravityV1Beta.POST("/models/*modelAction", h.Gateway.GeminiV1BetaModels)
	}

}

func dispatchCodexModelsGateway(c *gin.Context, openAIHandler, generatedHandler gin.HandlerFunc) {
	_, candidatesPresent := middleware.GetBillingGroupCandidatesFromContext(c)
	apiKey, _ := middleware.GetAPIKeyFromContext(c)
	if candidatesPresent || (apiKey != nil && apiKey.GroupRoute != nil) {
		generatedHandler(c)
		return
	}
	if getGroupPlatform(c) == service.PlatformOpenAI {
		openAIHandler(c)
		return
	}
	generatedHandler(c)
}

func preferRouteGroupForRequestModel(c *gin.Context, gatewayHandler *handler.GatewayHandler) {
	preferRouteGroupForExtractedModel(c, gatewayHandler, "", func(contentType string, body []byte) (string, error) {
		return strings.TrimSpace(gjson.GetBytes(body, "model").String()), nil
	})
}

func preferRouteGroupForOpenAIImagesRequest(c *gin.Context, gatewayHandler *handler.GatewayHandler) {
	preferRouteGroupForExtractedModel(c, gatewayHandler, service.DefaultOpenAIImageGenerationModel, service.ExtractOpenAIImagesRequestModel)
}

func preferRouteGroupForOpenAILiveRequest(c *gin.Context, gatewayHandler *handler.GatewayHandler) {
	if c == nil || c.Request == nil || c.Request.Body == nil {
		return
	}
	candidates, ok := middleware.GetBillingGroupCandidatesFromContext(c)
	if !ok {
		return
	}
	candidates = openAILiveRouteGroupCandidates(candidates)
	if len(candidates) == 0 {
		return
	}
	if err := middleware.ValidateLiveRequestJSON(c); err != nil {
		middleware.AbortWithGatewayJSONError(c, err)
		return
	}
	body, readErr := pkghttputil.PeekRequestBodyWithPrealloc(c.Request)
	if readErr != nil {
		middleware.AbortWithGatewayJSONError(c, readErr)
		return
	}
	model, extractErr := extractOpenAILiveRequestModel(c.GetHeader("Content-Type"), body, c.Request.Context())
	if extractErr != nil {
		middleware.AbortWithGatewayJSONError(c, extractErr)
		return
	}
	selection := candidates[0]
	if strings.TrimSpace(model) != "" {
		selection = selectRouteGroupForRequestModel(c.Request.Context(), gatewayHandler, candidates, model)
	}
	applyRouteGroupSelection(c, selection)
}

func preferRouteGroupForOpenAILiveSideband(c *gin.Context, gatewayHandler *handler.OpenAIGatewayHandler) {
	if c == nil || gatewayHandler == nil {
		return
	}
	groupID, ok := gatewayHandler.ResolveLiveSidebandGroupID(c)
	if !ok {
		return
	}
	candidates, ok := middleware.GetBillingGroupCandidatesFromContext(c)
	if !ok {
		return
	}
	for _, candidate := range openAILiveRouteGroupCandidates(candidates) {
		if candidate.Group.ID == groupID {
			applyRouteGroupSelection(c, candidate)
			return
		}
	}
}

func openAILiveRouteGroupCandidates(candidates []*service.APIKeyGroupSelection) []*service.APIKeyGroupSelection {
	liveCandidates := make([]*service.APIKeyGroupSelection, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate == nil || candidate.Group == nil || !candidate.Group.IsActive() {
			continue
		}
		if candidate.Group.Platform != service.PlatformOpenAI || !candidate.Group.AllowLive {
			continue
		}
		liveCandidates = append(liveCandidates, candidate)
	}
	return liveCandidates
}

func extractOpenAILiveRequestModel(contentType string, body []byte, contexts ...context.Context) (string, error) {
	mediaType, params, err := mime.ParseMediaType(strings.TrimSpace(contentType))
	if err != nil || !strings.EqualFold(mediaType, "multipart/form-data") {
		return strings.TrimSpace(gjson.GetBytes(body, "session.model").String()), nil
	}
	boundary := strings.TrimSpace(params["boundary"])
	if boundary == "" {
		return "", nil
	}
	reader := multipart.NewReader(bytes.NewReader(body), boundary)
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		if part.FormName() != "session" || part.FileName() != "" {
			continue
		}
		ctx := context.Background()
		if len(contexts) > 0 && contexts[0] != nil {
			ctx = contexts[0]
		}
		ctx, release := pkghttputil.WithRequestBodyMemoryScope(ctx)
		defer release()
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, "/", part)
		if err != nil {
			return "", err
		}
		data, err := pkghttputil.ReadRequestBodyWithPrealloc(request)
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(gjson.GetBytes(data, "model").String()), nil
	}
}

func preferRouteGroupForExtractedModel(
	c *gin.Context,
	gatewayHandler *handler.GatewayHandler,
	defaultModel string,
	extractModel func(contentType string, body []byte) (string, error),
) {
	if c == nil || c.Request == nil || c.Request.Body == nil || extractModel == nil {
		return
	}
	body, readErr := pkghttputil.PeekRequestBodyWithPrealloc(c.Request)
	if readErr != nil {
		middleware.AbortWithGatewayJSONError(c, readErr)
		return
	}
	if err := middleware.ValidateGatewayJSONBody(c, body); err != nil {
		middleware.AbortWithGatewayJSONError(c, err)
		return
	}
	model := strings.TrimSpace(defaultModel)
	extractedModel, extractErr := extractModel(c.GetHeader("Content-Type"), body)
	if extractErr != nil {
		middleware.AbortWithGatewayJSONError(c, extractErr)
		return
	}
	if strings.TrimSpace(extractedModel) != "" {
		model = strings.TrimSpace(extractedModel)
	}
	if model == "" {
		return
	}
	candidates, ok := middleware.GetBillingGroupCandidatesFromContext(c)
	if !ok || len(candidates) == 0 {
		return
	}
	if original, captured := handler.CompositePlatformRequestModel(c); captured {
		model = original
		if selection, handled := selectCompositeGenerationGroup(c, candidates, model); handled {
			applyRouteGroupSelection(c, selection)
			return
		}
	}
	applyRouteGroupSelection(c, selectRouteGroupForRequestModel(c.Request.Context(), gatewayHandler, candidates, model))
}

// Gemini models 在白名单和合成路由解析之前选择协议兼容的已授权分组。
func geminiModelsGroupMiddleware(resolver *service.CompositeRouteResolver) gin.HandlerFunc {
	return func(c *gin.Context) {
		switch c.FullPath() {
		case "/v1beta/models", "/v1beta/models/:model", "/v1beta/models/*modelAction":
			preferRouteGroupForGemini(c, resolver)
		}
		c.Next()
	}
}

// 显式缓存在白名单准入之前选组；资源操作必须先绑定缓存归属组。
func geminiCachedContentsGroupMiddleware(h *handler.GatewayHandler) gin.HandlerFunc {
	return func(c *gin.Context) {
		switch c.FullPath() {
		case "/v1beta/cachedContents":
			preferRouteGroupForPlatform(c, service.PlatformGemini)
		case "/v1beta/cachedContents/:cacheID":
			if !h.SelectGeminiCachedContentsGroup(c) {
				c.Abort()
				return
			}
		}
		c.Next()
	}
}

func preferRouteGroupForPlatform(c *gin.Context, platform string) {
	if c == nil {
		return
	}
	candidates, ok := middleware.GetBillingGroupCandidatesFromContext(c)
	if !ok || len(candidates) == 0 {
		return
	}
	applyRouteGroupSelection(c, selectRouteGroupForPlatform(candidates, platform))
}

// preferRouteGroupForGemini selects the first candidate that can serve the
// Gemini native endpoint. A prior candidate may be an OpenAI/Anthropic group,
// which must be skipped before the handler checks its platform. Composite
// candidates are resolved against the request model and Gemini endpoint so a
// stale target from a previous candidate cannot leak into the new dispatch.
func preferRouteGroupForGemini(c *gin.Context, resolver *service.CompositeRouteResolver) {
	if c == nil || c.Request == nil {
		return
	}
	candidates, ok := middleware.GetBillingGroupCandidatesFromContext(c)
	if !ok || len(candidates) == 0 {
		return
	}
	model := compositeGeminiModelFromParams(c)
	for _, candidate := range candidates {
		if candidate == nil || candidate.Group == nil || !candidate.Group.IsActive() {
			continue
		}
		group := candidate.Group
		// Discovery details belong to the union catalogue, so a model denied
		// by one group may still be served by another authorized group.
		// Generation keeps its existing ordered billing/allowlist behavior.
		if c.Request.Method == http.MethodGet && model != "" && group.ModelAllowlistEnabled() && !group.ModelAllowlist.Allows(model) {
			continue
		}
		if group.Platform == service.PlatformGemini {
			applyRouteGroupSelection(c, candidate)
			return
		}
		if group.Platform != service.PlatformComposite {
			continue
		}
		if model == "" {
			// models 列表沿用合成 Gemini 中间件的默认目标，不需要模型解析。
			applyRouteGroupSelection(c, candidate)
			return
		}
		if resolver == nil {
			resolver = service.NewCompositeRouteResolver(nil)
		}
		decisions, err := resolver.ResolveCandidates(c.Request.Context(), group.ID, model, service.CompositeRouteEndpointGemini)
		if c.Request.Method != http.MethodGet && !compositeGenerationRequest(c) {
			var first service.CompositeRouteDecision
			first, err = resolver.Resolve(c.Request.Context(), group.ID, model, service.CompositeRouteEndpointGemini)
			decisions = []service.CompositeRouteDecision{first}
		}
		if err != nil {
			continue
		}
		var decision service.CompositeRouteDecision
		for _, candidateDecision := range decisions {
			compatible := handler.CompositePlatformDecisionCompatible(service.CompositeRouteEndpointGemini, candidateDecision)
			if c.Request.Method != http.MethodGet && !compositeGenerationRequest(c) {
				compatible = candidateDecision.Matched && (candidateDecision.TargetPlatform == service.PlatformGemini || candidateDecision.TargetPlatform == service.PlatformAntigravity)
			}
			if compatible {
				decision = candidateDecision
				break
			}
		}
		if !decision.Matched {
			continue
		}
		applyRouteGroupSelection(c, candidate)
		c.Request = c.Request.WithContext(service.WithCompositeRouteDecision(
			service.ClearCompositeRouteContext(c.Request.Context()), decision,
		))
		return
	}
}

func selectRouteGroupForPlatform(candidates []*service.APIKeyGroupSelection, platform string) *service.APIKeyGroupSelection {
	for _, candidate := range candidates {
		if candidate != nil && candidate.Group != nil && candidate.Group.IsActive() && candidate.Group.Platform == platform {
			return candidate
		}
	}
	return nil
}

func applyRouteGroupSelection(c *gin.Context, selection *service.APIKeyGroupSelection) {
	if c == nil || selection == nil || selection.Group == nil || selection.Group.ID <= 0 {
		return
	}
	apiKey, ok := middleware.GetAPIKeyFromContext(c)
	if !ok || apiKey == nil {
		return
	}
	state, _ := middleware.GetBillingGroupRouteStateFromContext(c)
	if state != nil && orderedModelRoute(c) {
		// Inventory is a dispatch hint, not a diagnosis. Keep the first
		// unprocessed candidate handled by the same protocol implementation.
		candidates, _ := middleware.GetBillingGroupCandidatesFromContext(c)
		_, replayCaptured := handler.CompositePlatformRequestModel(c)
		hasComposite := false
		for _, candidate := range candidates {
			if candidate != nil && candidate.Group != nil && candidate.Group.Platform == service.PlatformComposite {
				hasComposite = true
				break
			}
		}
		replayCaptured = replayCaptured && hasComposite
		for _, candidate := range candidates {
			if candidate == nil || candidate.Group == nil || !candidate.Group.IsActive() || state.SelectionProcessed(candidate) || (replayCaptured && candidate != selection) || !sameRouteDispatchFamily(c, candidate.Group, selection.Group) {
				continue
			}
			if err := middleware.ValidateBillingGroupModelAllowlist(c, candidate.Group); err != nil {
				state.RecordSelectionFailureFromError(candidate, service.GroupFailurePhaseHandler, err)
				continue
			}
			selection = candidate
			break
		}
		if state.SelectionProcessed(selection) || middleware.ValidateBillingGroupModelAllowlist(c, selection.Group) != nil {
			return
		}
		state.BypassBeforeSelection(selection)
	}
	previousGroupID := int64(0)
	if apiKey.Group != nil {
		previousGroupID = apiKey.Group.ID
	}
	middleware.ApplyAPIKeyBillingGroupSelection(c, apiKey, selection)
	c.Request = c.Request.WithContext(service.WithCompositeBillingSelection(c.Request.Context(), selection))
	if previousGroupID != selection.Group.ID {
		c.Request = c.Request.WithContext(service.ClearCompositeRouteContext(c.Request.Context()))
	}
}

func orderedModelRoute(c *gin.Context) bool {
	if c == nil || c.Request == nil || c.Request.Method != http.MethodPost {
		return false
	}
	path := c.FullPath()
	if path == "" {
		path = c.Request.URL.Path
	}
	return strings.HasSuffix(path, "/messages") || strings.HasSuffix(path, "/chat/completions") ||
		strings.HasSuffix(path, "/responses") || strings.Contains(path, "/responses/") ||
		strings.HasSuffix(path, "/images/generations") || strings.HasSuffix(path, "/images/edits") ||
		strings.HasSuffix(path, "/embeddings") ||
		strings.HasSuffix(path, "/models/*modelAction")
}

func sameRouteDispatchFamily(c *gin.Context, first, second *service.Group) bool {
	if first.Platform == service.PlatformComposite || second.Platform == service.PlatformComposite {
		// Composite dispatch requires its own resolved decision, not only a type match.
		return first == second
	}
	if first.Platform == second.Platform {
		return true
	}
	path := c.FullPath()
	if path == "" && c.Request != nil {
		path = c.Request.URL.Path
	}
	if strings.HasSuffix(path, "/messages") || strings.HasSuffix(path, "/chat/completions") || strings.Contains(path, "/responses") {
		openAI := func(platform string) bool {
			return domain.UsesOpenAIGateway(platform) || (platform == service.PlatformKiro && !strings.HasSuffix(path, "/messages"))
		}
		return openAI(first.Platform) == openAI(second.Platform)
	}
	return false
}

func selectRouteGroupForRequestModel(ctx context.Context, gatewayHandler *handler.GatewayHandler, candidates []*service.APIKeyGroupSelection, model string) *service.APIKeyGroupSelection {
	if len(candidates) == 0 {
		return nil
	}
	if gatewayHandler != nil {
		groups := make([]*service.Group, 0, len(candidates))
		for _, candidate := range candidates {
			if candidate == nil || candidate.Group == nil || candidate.Group.ID <= 0 {
				continue
			}
			groups = append(groups, candidate.Group)
		}
		if selectedGroup := gatewayHandler.SelectFirstRouteGroupSupportingModel(ctx, groups, model); selectedGroup != nil {
			for _, candidate := range candidates {
				if candidate != nil && candidate.Group == selectedGroup {
					return candidate
				}
			}
		}
	}
	if isOpenAIModelID(model) {
		for _, candidate := range candidates {
			if candidate != nil && candidate.Group != nil && candidate.Group.Platform == service.PlatformOpenAI {
				return candidate
			}
		}
	}
	if isClaudeModelID(model) {
		for _, candidate := range candidates {
			if candidate != nil && candidate.Group != nil && supportsClaudeRequestInterface(candidate.Group.Platform) {
				return candidate
			}
		}
	}
	return candidates[0]
}

func isOpenAIModelID(model string) bool {
	model = strings.ToLower(strings.TrimSpace(model))
	return strings.HasPrefix(model, "gpt-") ||
		strings.HasPrefix(model, "o1") ||
		strings.HasPrefix(model, "o3") ||
		strings.HasPrefix(model, "o4") ||
		strings.HasPrefix(model, "text-") ||
		strings.HasPrefix(model, "dall-e") ||
		strings.HasPrefix(model, "tts-") ||
		strings.HasPrefix(model, "whisper") ||
		strings.HasPrefix(model, "omni-")
}

func isClaudeModelID(model string) bool {
	model = strings.ToLower(strings.TrimSpace(model))
	return strings.HasPrefix(model, "claude-")
}

func supportsClaudeRequestInterface(platform string) bool {
	switch platform {
	case service.PlatformAnthropic, service.PlatformKiro, service.PlatformAntigravity:
		return true
	default:
		return false
	}
}

// getGroupPlatform extracts the group platform from the API Key stored in context.
func getGroupPlatform(c *gin.Context) string {
	apiKey, ok := middleware.GetAPIKeyFromContext(c)
	if !ok || apiKey.Group == nil {
		return ""
	}
	if apiKey.Group.Platform == service.PlatformComposite {
		if platform, ok := service.ResolvedTargetPlatformFromContext(c.Request.Context()); ok {
			return platform
		}
	}
	return apiKey.Group.Platform
}

func compositeTargetPlatformMiddleware(resolver *service.CompositeRouteResolver) gin.HandlerFunc {
	if resolver == nil {
		resolver = service.NewCompositeRouteResolver(nil)
	}
	return func(c *gin.Context) {
		c.Set(middleware.BillingGroupCompositeResolverKey, resolver)
		if c.Request != nil {
			c.Set(middleware.BillingGroupCompositeEndpointKey, compositeRouteEndpointForPath(c.Request.URL.Path))
		}
		if !captureCompositeGenerationRequest(c, c.GetString(middleware.BillingGroupCompositeEndpointKey)) {
			return
		}
		apiKey, ok := middleware.GetAPIKeyFromContext(c)
		if !ok || apiKey == nil || apiKey.Group == nil || apiKey.Group.Platform != service.PlatformComposite {
			c.Next()
			return
		}
		if c.Request == nil || c.Request.Method == http.MethodGet {
			c.Next()
			return
		}

		body, err := pkghttputil.ReadRequestBodyWithPrealloc(c.Request)
		if err != nil {
			if middleware.RejectRequestBodyReadError(c, "middleware.composite_route", err) {
				return
			}
			middleware.AbortWithRequestBodyReadFailure(c, "middleware.composite_route", err)
			return
		}

		if err := middleware.ValidateGatewayJSONBody(c, body); err != nil {
			middleware.AbortWithGatewayJSONError(c, err)
			return
		}

		// Live 入口按 session.model 分发并改写（与白名单准入、Live handler 的
		// 解析保持一致），避免顶层 model 别名与 session 模型不一致时改错对象。
		routePath := c.FullPath()
		model := requestmodel.FromBodyForRoute(routePath, c.GetHeader("Content-Type"), body)
		if model != "" {
			decision, err := resolveInitialCompositeDecision(c, resolver, apiKey.Group.ID, model, compositeRouteEndpointForPath(c.Request.URL.Path))
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"type": "server_error", "message": "Failed to resolve composite model route"}})
				c.Abort()
				return
			}
			// 含 OAuth 账号的跨平台歧义是分组配置错误：拒绝而不是放行。否则未解析的
			// 请求落到默认 Anthropic handler，handler 再按模型名前缀另猜平台，
			// OAuth 凭据被送进不匹配的协议管线（如 ChatGPT token 发往 Anthropic）。
			if decision.OAuthAmbiguous() {
				service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
				c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": gin.H{"type": "invalid_request_error", "message": decision.AmbiguousMessage()}})
				return
			}
			if decision.Matched {
				c.Request = c.Request.WithContext(service.WithCompositeRouteDecision(c.Request.Context(), decision))
				if upstreamModel := strings.TrimSpace(decision.UpstreamModel); upstreamModel != "" && upstreamModel != model && gjson.ValidBytes(body) {
					if _, modelPath := requestmodel.JSONModelPathForRoute(routePath, body); modelPath != "" {
						rewritten, rewriteErr := sjson.SetBytes(body, modelPath, upstreamModel)
						if rewriteErr != nil {
							c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": gin.H{"type": "server_error", "message": "Failed to apply composite model route"}})
							return
						}
						body = service.RewriteCompositeRequestModel(rewritten, modelPath, upstreamModel)
					}
				}
			}
		}
		if err := middleware.ValidateGatewayJSONBody(c, body); err != nil {
			middleware.AbortWithGatewayJSONError(c, err)
			return
		}
		requestmodel.ResetRequestBody(c.Request, body)
		c.Next()
	}
}

func compositeGeminiTargetPlatformMiddleware(resolver *service.CompositeRouteResolver) gin.HandlerFunc {
	if resolver == nil {
		resolver = service.NewCompositeRouteResolver(nil)
	}
	return func(c *gin.Context) {
		c.Set(middleware.BillingGroupCompositeResolverKey, resolver)
		c.Set(middleware.BillingGroupCompositeEndpointKey, service.CompositeRouteEndpointGemini)
		if !captureCompositeGenerationRequest(c, service.CompositeRouteEndpointGemini) {
			return
		}
		apiKey, ok := middleware.GetAPIKeyFromContext(c)
		if ok && apiKey != nil && apiKey.Group != nil && apiKey.Group.Platform == service.PlatformComposite {
			model := compositeGeminiModelFromParams(c)
			if model != "" {
				decision, err := resolveInitialCompositeDecision(c, resolver, apiKey.Group.ID, model, service.CompositeRouteEndpointGemini)
				if err != nil {
					c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"type": "server_error", "message": "Failed to resolve composite model route"}})
					c.Abort()
					return
				}
				if decision.Matched {
					c.Request = c.Request.WithContext(service.WithCompositeRouteDecision(c.Request.Context(), decision))
				}
			}
			if _, resolved := service.ResolvedTargetPlatformFromContext(c.Request.Context()); !resolved {
				c.Request = c.Request.WithContext(service.WithResolvedTargetPlatform(c.Request.Context(), service.PlatformGemini))
			}
		}
		c.Next()
	}
}

// grokCustomVoiceEndpoint derives the upstream Voice endpoint for the
// /custom-voices/:voice_id[/audio] routes.
//
// The /audio suffix must be decided from the matched route template, not from
// the raw URL path: a voice literally named "audio" makes GET
// /custom-voices/audio match /custom-voices/:voice_id, and a raw-path suffix
// check would rewrite it to custom-voices/audio/audio — turning a profile
// lookup into an audio download.
func grokCustomVoiceEndpoint(c *gin.Context) string {
	endpoint := "custom-voices/" + c.Param("voice_id")
	if strings.HasSuffix(c.FullPath(), "/:voice_id/audio") {
		endpoint += "/audio"
	}
	return endpoint
}

func compositeGeminiModelFromParams(c *gin.Context) string {
	if c == nil {
		return ""
	}
	if model := strings.TrimSpace(c.Param("model")); model != "" {
		return model
	}
	modelAction := strings.TrimPrefix(strings.TrimSpace(c.Param("modelAction")), "/")
	if modelAction == "" {
		return ""
	}
	if idx := strings.LastIndex(modelAction, ":"); idx >= 0 {
		return strings.TrimSpace(modelAction[:idx])
	}
	return modelAction
}

func compositeRouteEndpointForPath(path string) string {
	switch {
	case strings.Contains(path, "/messages/count_tokens"):
		return service.CompositeRouteEndpointCountTokens
	case strings.Contains(path, "/messages"):
		return service.CompositeRouteEndpointMessages
	case strings.Contains(path, "/responses"),
		strings.Contains(path, "/alpha/search"),
		strings.Contains(path, "/realtime/calls"),
		strings.HasSuffix(strings.TrimRight(path, "/"), "/live"):
		return service.CompositeRouteEndpointResponses
	case strings.Contains(path, "/chat/completions"):
		return service.CompositeRouteEndpointChatCompletions
	case strings.Contains(path, "/embeddings"):
		return service.CompositeRouteEndpointEmbeddings
	case strings.Contains(path, "/images/"):
		return service.CompositeRouteEndpointImages
	case strings.Contains(path, "/v1beta/"):
		return service.CompositeRouteEndpointGemini
	default:
		return service.CompositeRouteEndpointAny
	}
}

func compositeGenerationRequest(c *gin.Context) bool {
	if c == nil || c.Request == nil || c.Request.Method != http.MethodPost || middleware.HasForcePlatform(c) {
		return false
	}
	path := c.Request.URL.Path
	if strings.HasSuffix(path, "/messages") || strings.HasSuffix(path, "/chat/completions") || strings.HasSuffix(path, "/responses") || strings.HasSuffix(path, "/responses/compact") {
		return true
	}
	return strings.Contains(path, "/v1beta/models/") && (strings.HasSuffix(path, ":generateContent") || strings.HasSuffix(path, ":streamGenerateContent"))
}

func captureCompositeGenerationRequest(c *gin.Context, endpoint string) bool {
	if !compositeGenerationRequest(c) {
		return true
	}
	body, err := pkghttputil.PeekRequestBodyWithPrealloc(c.Request)
	if err != nil {
		if middleware.RejectRequestBodyReadError(c, "middleware.composite_route", err) {
			return false
		}
		middleware.AbortWithRequestBodyReadFailure(c, "middleware.composite_route", err)
		return false
	}
	if err := middleware.ValidateGatewayJSONBody(c, body); err != nil {
		middleware.AbortWithGatewayJSONError(c, err)
		return false
	}
	model := requestmodel.FromBodyForRoute(c.FullPath(), c.GetHeader("Content-Type"), body)
	if endpoint == service.CompositeRouteEndpointGemini {
		model = compositeGeminiModelFromParams(c)
	}
	handler.CaptureCompositePlatformRequest(c, endpoint, model, body)
	return !c.IsAborted()
}

// Only generation requests with a Composite option use this dispatch-aware
// preselection. Inventory hints must not discard a group whose later candidate
// is compatible with the inbound protocol.
func selectCompositeGenerationGroup(c *gin.Context, candidates []*service.APIKeyGroupSelection, model string) (*service.APIKeyGroupSelection, bool) {
	involved := false
	for _, candidate := range candidates {
		if candidate != nil && candidate.Group != nil && candidate.Group.Platform == service.PlatformComposite {
			involved = true
			break
		}
	}
	if !involved {
		return nil, false
	}
	value, _ := c.Get(middleware.BillingGroupCompositeResolverKey)
	resolver, _ := value.(*service.CompositeRouteResolver)
	if resolver == nil {
		resolver = service.NewCompositeRouteResolver(nil)
	}
	endpoint := c.GetString(middleware.BillingGroupCompositeEndpointKey)
	state, _ := middleware.GetBillingGroupRouteStateFromContext(c)
	for _, candidate := range candidates {
		if candidate == nil || candidate.Group == nil || !candidate.Group.IsActive() || (state != nil && state.SelectionProcessed(candidate)) {
			continue
		}
		if err := middleware.ValidateBillingGroupModelAllowlist(c, candidate.Group); err != nil {
			if state != nil {
				state.RecordSelectionFailureFromError(candidate, service.GroupFailurePhaseHandler, err)
			}
			continue
		}
		if candidate.Group.Platform != service.PlatformComposite {
			if handler.CompositePlatformDecisionCompatible(endpoint, service.CompositeRouteDecision{Matched: true, TargetPlatform: candidate.Group.Platform, UpstreamModel: model}) {
				return candidate, true
			}
			continue
		}
		decisions, err := resolver.ResolveCandidates(c.Request.Context(), candidate.Group.ID, model, endpoint)
		if err != nil {
			// Resolution errors remain local errors of this selected group.
			return candidate, true
		}
		for _, decision := range decisions {
			if handler.CompositePlatformDecisionCompatible(endpoint, decision) || decision.OAuthAmbiguous() {
				return candidate, true
			}
		}
	}
	return nil, false
}

func resolveInitialCompositeDecision(c *gin.Context, resolver *service.CompositeRouteResolver, groupID int64, model, endpoint string) (service.CompositeRouteDecision, error) {
	_, captured := handler.CompositePlatformRequestModel(c)
	if captured || (endpoint == service.CompositeRouteEndpointGemini && c.Request.Method == http.MethodGet && !middleware.HasForcePlatform(c)) {
		decisions, err := resolver.ResolveCandidates(c.Request.Context(), groupID, model, endpoint)
		if err != nil {
			return service.CompositeRouteDecision{}, err
		}
		for _, decision := range decisions {
			if handler.CompositePlatformDecisionCompatible(endpoint, decision) {
				return decision, nil
			}
		}
		if len(decisions) > 0 {
			return decisions[0], nil
		}
	}
	return resolver.Resolve(c.Request.Context(), groupID, model, endpoint)
}
