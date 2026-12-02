package handler

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// ImagesPreuploads handles OpenAI image preupload requests.
// POST /v1/images/preuploads
// POST /images/preuploads
func (h *OpenAIGatewayHandler) ImagesPreuploads(c *gin.Context) {
	c.Request = c.Request.WithContext(service.WithOpenAIImagesEndpoint(c.Request.Context()))
	streamStarted := false
	defer h.recoverResponsesPanic(c, &streamStarted)

	requestStart := time.Now()

	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return
	}
	if apiKey.Group == nil {
		h.errorResponse(c, http.StatusNotFound, "not_found_error", "Images API is not supported for this platform")
		return
	}

	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusInternalServerError, "api_error", "User context not found")
		return
	}
	reqLog := requestLogger(
		c,
		"handler.openai_gateway.images_preuploads",
		zap.Int64("user_id", subject.UserID),
		zap.Int64("api_key_id", apiKey.ID),
		zap.Any("group_id", apiKey.GroupID),
	)
	if !h.ensureResponsesDependencies(c, reqLog) {
		return
	}

	body, err := pkghttputil.ReadRequestBodyWithPrealloc(c.Request)
	if err != nil {
		if handleRequestBodyReadError(c, reqLog, err) {
			return
		}
		status, message := requestBodyReadFailure(reqLog, c.Request, err)
		h.errorResponse(c, status, "invalid_request_error", message)
		return
	}
	if len(body) == 0 {
		middleware2.RecordExcelDashboardIngressMessage(c, "Request body is empty")
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Request body is empty")
		return
	}
	setOpsRequestContext(c, "", false)

	subscription, _ := middleware2.GetSubscriptionFromContext(c)
	service.SetOpsLatencyMs(c, service.OpsAuthLatencyMsKey, time.Since(requestStart).Milliseconds())
	validateImagesPreuploadBillingGroup := func(candidateKey *service.APIKey, candidateSub *service.UserSubscription) error {
		if candidateKey == nil || candidateKey.Group == nil || candidateKey.Group.Platform != service.PlatformOpenAI {
			return service.ErrGroupEndpointNotSupported
		}
		if !service.GroupAllowsImageGeneration(candidateKey.Group) {
			return service.ErrGroupImageNotSupported
		}
		return h.billingCacheService.CheckBillingEligibility(c.Request.Context(), candidateKey.User, candidateKey, candidateKey.Group, candidateSub, service.QuotaPlatform(c.Request.Context(), candidateKey))
	}
	if err := validateImagesPreuploadBillingGroup(apiKey, subscription); err != nil {
		reqLog.Info("openai.images_preupload.billing_eligibility_check_failed", zap.Error(err))
		if !tryAdvanceAPIKeyToNextBillingGroupAfterValidationFailure(c, &apiKey, &subscription, err, streamStarted, false, validateImagesPreuploadBillingGroup) {
			if h.handleOpenAIMultiGroupRouteUnavailable(c, streamStarted) {
				return
			}
			if errors.Is(err, service.ErrGroupRequestNotSupported) {
				h.errorResponse(c, http.StatusNotFound, "not_found_error", "Images API is not supported for this platform")
				return
			}
			status, code, message, reason, metadata, retryAfter := billingErrorDetailsWithMetadata(c.Request, err)
			if retryAfter > 0 {
				c.Header("Retry-After", strconv.Itoa(retryAfter))
			}
			h.errorResponseWithMetadata(c, status, code, message, reason, metadata)
			return
		}
	}

	parsed, err := h.gatewayService.ParseOpenAIImagePreuploadRequest(c.Request.Context(), body, c.GetHeader("Content-Type"))
	if err != nil {
		middleware2.RecordExcelDashboardIngressError(c, err)
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	reqLog = reqLog.With(zap.String("model", parsed.Model), zap.Int("image_count", len(parsed.Uploads)))
	setOpsRequestContext(c, parsed.Model, false)
	setOpsEndpointContext(c, "", int16(service.RequestTypeFromLegacy(false, false)))

	userReleaseFunc, userAcquired := h.acquireResponsesUserSlot(c, subject.UserID, subject.Concurrency, false, &streamStarted, reqLog)
	if !userAcquired {
		return
	}
	if userReleaseFunc != nil {
		defer userReleaseFunc()
	}

	routingStart := time.Now()
	failedAccountIDs := make(map[int64]struct{})
	profitVetoCount := 0
	switchCount := 0
	maxAccountSwitches := h.maxAccountSwitches
	if maxAccountSwitches <= 0 {
		maxAccountSwitches = 3
	}
	var lastAccountSlotWaitErr error
	advanceImagesPreuploadBillingGroup := func(groupErr error) bool {
		recordCurrentBillingGroupAccountFailure(c, groupErr, streamStarted, false)
		if !tryAdvanceAPIKeyToNextBillingGroupValidated(c, &apiKey, &subscription, groupErr, streamStarted, false, validateImagesPreuploadBillingGroup) {
			return false
		}
		failedAccountIDs = make(map[int64]struct{})
		profitVetoCount = 0
		switchCount = 0
		lastAccountSlotWaitErr = nil
		routingStart = time.Now()
		return true
	}

	for {
		selection, scheduleDecision, err := h.gatewayService.SelectAccountForOpenAIImagePreuploadWithExclusions(
			c.Request.Context(),
			apiKey.GroupID,
			"",
			parsed.Model,
			failedAccountIDs,
		)
		if err != nil {
			if h.handleOpenAIAccountSelectFailureAbort(c, reqLog, "openai.images_preupload.account_select_failed", apiKey.GroupID, apiKey.Group, parsed.Model, scheduleDecision, err, len(failedAccountIDs), streamStarted) {
				return
			}
			if advanceImagesPreuploadBillingGroup(err) {
				continue
			}
			if h.handleOpenAIMultiGroupRouteUnavailable(c, streamStarted) {
				return
			}
			if lastAccountSlotWaitErr != nil && shouldReplayOpenAIAccountSlotWaitError(scheduleDecision, err) {
				h.handleConcurrencyError(c, lastAccountSlotWaitErr, "account", streamStarted)
				return
			}
			if len(failedAccountIDs) > 0 {
				h.handleOpenAINoAvailableAccounts(c, http.StatusServiceUnavailable, apiKey.GroupID, apiKey.Group, parsed.Model, scheduleDecision, err, len(failedAccountIDs), streamStarted)
				return
			}
			h.errorResponse(c, http.StatusServiceUnavailable, "api_error", "No available backend-enabled OpenAI OAuth accounts")
			return
		}
		if selection == nil || selection.Account == nil {
			logOpenAIAccountSelectFailure(c, reqLog, "openai.images_preupload.account_select_failed", scheduleDecision, service.ErrNoAvailableAccounts, len(failedAccountIDs))
			if advanceImagesPreuploadBillingGroup(service.ErrNoAvailableAccounts) {
				continue
			}
			if h.handleOpenAIMultiGroupRouteUnavailable(c, streamStarted) {
				return
			}
			if lastAccountSlotWaitErr != nil && shouldReplayOpenAIAccountSlotWaitError(scheduleDecision, service.ErrNoAvailableAccounts) {
				h.handleConcurrencyError(c, lastAccountSlotWaitErr, "account", streamStarted)
				return
			}
			if len(failedAccountIDs) > 0 {
				h.handleOpenAINoAvailableAccounts(c, http.StatusServiceUnavailable, apiKey.GroupID, apiKey.Group, parsed.Model, scheduleDecision, service.ErrNoAvailableAccounts, len(failedAccountIDs), streamStarted)
				return
			}
			h.errorResponse(c, http.StatusServiceUnavailable, "api_error", "No available backend-enabled OpenAI OAuth accounts")
			return
		}
		account := selection.Account
		setOpsSelectedAccount(c, account.ID, account.Platform)

		accountReleaseFunc, acquireStatus, acquireErr := h.acquireResponsesAccountSlotWithDecisionOptions(c, apiKey.GroupID, "", selection, scheduleDecision, false, &streamStarted, reqLog, openAIAccountSlotAcquireOptions{
			validateAccountAdmission: true,
			accountAdmissionCheck:    h.gatewayService.AccountSlotAdmissionCheckForModel(c.Request.Context(), account, parsed.Model),
		})
		switch acquireStatus {
		case openAIAccountSlotAcquireSucceeded:
			account = selection.Account
			if accountReleaseFunc != nil {
				defer accountReleaseFunc()
			}
			service.SetOpsLatencyMs(c, service.OpsRoutingLatencyMsKey, time.Since(routingStart).Milliseconds())

			owner := fmt.Sprintf("user:%d", subject.UserID)
			forwardStart := time.Now()
			response, err := h.gatewayService.CreateOpenAIImagePreupload(c.Request.Context(), account, owner, parsed)
			service.SetOpsLatencyMs(c, service.OpsUpstreamLatencyMsKey, time.Since(forwardStart).Milliseconds())
			if err != nil {
				status, errType := service.OpenAIImagePreuploadErrorStatusAndType(err)
				if status == http.StatusOK {
					status = http.StatusBadGateway
				}
				reqLog.Warn("openai.images_preupload.failed", zap.Int64("account_id", account.ID), zap.Error(err))
				h.errorResponse(c, status, errType, err.Error())
				return
			}

			reqLog.Info("openai.images_preupload.completed", zap.Int64("account_id", account.ID), zap.String("session_id", response.ID), zap.Int("image_count", len(response.Images)))
			c.JSON(http.StatusOK, response)
			return
		case openAIAccountSlotAcquireRetrySelection:
			if errors.Is(acquireErr, errOpenAIAccountSlotProfitVetoed) {
				if !recordOpenAIProfitVeto(failedAccountIDs, account.ID, &profitVetoCount) {
					if advanceImagesPreuploadBillingGroup(service.ErrNoAvailableAccounts) {
						continue
					}
					if h.handleOpenAIMultiGroupRouteUnavailable(c, streamStarted) {
						return
					}
					h.handleOpenAIProfitVetoExhausted(c, streamStarted, reqLog, profitVetoCount)
					return
				}
				continue
			}
			lastAccountSlotWaitErr = acquireErr
			h.gatewayService.RecordOpenAIAccountSwitch()
			failedAccountIDs[account.ID] = struct{}{}
			if switchCount >= maxAccountSwitches {
				if advanceImagesPreuploadBillingGroup(acquireErr) {
					continue
				}
				if h.handleOpenAIMultiGroupRouteUnavailable(c, streamStarted) {
					return
				}
				h.handleConcurrencyError(c, acquireErr, "account", streamStarted)
				return
			}
			switchCount++
			reqLog.Warn("openai.images_preupload.account_slot_wait_timeout_switching",
				zap.Int64("account_id", account.ID),
				zap.Int("switch_count", switchCount),
				zap.Int("max_switches", maxAccountSwitches),
			)
			continue
		default:
			return
		}
	}
}
