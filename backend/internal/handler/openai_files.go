package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// Files handles standard OpenAI Files upload requests.
// POST /v1/files
func (h *OpenAIGatewayHandler) Files(c *gin.Context) {
	streamStarted := false
	defer h.recoverResponsesPanic(c, &streamStarted)

	requestStart := time.Now()
	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return
	}
	if apiKey.Group == nil {
		h.errorResponse(c, http.StatusNotFound, "not_found_error", "Files API is not supported for this platform")
		return
	}
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusInternalServerError, "api_error", "User context not found")
		return
	}
	reqLog := requestLogger(
		c,
		"handler.openai_gateway.files",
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
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Request body is empty")
		return
	}
	setOpsRequestContext(c, "", false)

	subscription, _ := middleware2.GetSubscriptionFromContext(c)
	service.SetOpsLatencyMs(c, service.OpsAuthLatencyMsKey, time.Since(requestStart).Milliseconds())
	validateFilesBillingGroup := func(candidateKey *service.APIKey, candidateSub *service.UserSubscription) error {
		if candidateKey == nil || candidateKey.Group == nil || candidateKey.Group.Platform != service.PlatformOpenAI {
			return service.ErrGroupEndpointNotSupported
		}
		return h.billingCacheService.CheckBillingEligibility(c.Request.Context(), candidateKey.User, candidateKey, candidateKey.Group, candidateSub, service.QuotaPlatform(c.Request.Context(), candidateKey))
	}
	if err := validateFilesBillingGroup(apiKey, subscription); err != nil {
		reqLog.Info("openai.files.billing_eligibility_check_failed", zap.Error(err))
		if !tryAdvanceAPIKeyToNextBillingGroupAfterValidationFailure(c, &apiKey, &subscription, err, streamStarted, false, validateFilesBillingGroup) {
			if h.handleOpenAIMultiGroupRouteUnavailable(c, streamStarted) {
				return
			}
			if errors.Is(err, service.ErrGroupRequestNotSupported) {
				h.errorResponse(c, http.StatusNotFound, "not_found_error", "Files API is not supported for this platform")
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

	parsed, err := service.ParseOpenAIFileUploadRequest(body, c.GetHeader("Content-Type"))
	if err != nil {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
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
	advanceFilesBillingGroup := func(groupErr error) bool {
		recordCurrentBillingGroupAccountFailure(c, groupErr, streamStarted, false)
		if !tryAdvanceAPIKeyToNextBillingGroupValidated(c, &apiKey, &subscription, groupErr, streamStarted, false, validateFilesBillingGroup) {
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
		selection, scheduleDecision, err := h.gatewayService.SelectAccountForOpenAIFileUploadWithExclusions(c.Request.Context(), apiKey.GroupID, failedAccountIDs)
		if err != nil {
			if h.handleOpenAIAccountSelectFailureAbort(c, reqLog, "openai.files.account_select_failed", apiKey.GroupID, apiKey.Group, "", scheduleDecision, err, len(failedAccountIDs), streamStarted) {
				return
			}
			if advanceFilesBillingGroup(err) {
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
				h.handleOpenAINoAvailableAccounts(c, http.StatusServiceUnavailable, apiKey.GroupID, apiKey.Group, "", scheduleDecision, err, len(failedAccountIDs), streamStarted)
				return
			}
			h.errorResponse(c, http.StatusServiceUnavailable, "api_error", "No available OpenAI accounts")
			return
		}
		if selection == nil || selection.Account == nil {
			logOpenAIAccountSelectFailure(c, reqLog, "openai.files.account_select_failed", scheduleDecision, service.ErrNoAvailableAccounts, len(failedAccountIDs))
			if advanceFilesBillingGroup(service.ErrNoAvailableAccounts) {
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
				h.handleOpenAINoAvailableAccounts(c, http.StatusServiceUnavailable, apiKey.GroupID, apiKey.Group, "", scheduleDecision, service.ErrNoAvailableAccounts, len(failedAccountIDs), streamStarted)
				return
			}
			h.errorResponse(c, http.StatusServiceUnavailable, "api_error", "No available OpenAI accounts")
			return
		}
		account := selection.Account
		setOpsSelectedAccount(c, account.ID, account.Platform)

		accountReleaseFunc, acquireStatus, acquireErr := h.acquireResponsesAccountSlotWithDecision(c, apiKey.GroupID, "", selection, scheduleDecision, false, &streamStarted, reqLog)
		switch acquireStatus {
		case openAIAccountSlotAcquireSucceeded:
			account = selection.Account
			if accountReleaseFunc != nil {
				defer accountReleaseFunc()
			}
			service.SetOpsLatencyMs(c, service.OpsRoutingLatencyMsKey, time.Since(routingStart).Milliseconds())

			forwardStart := time.Now()
			response, err := h.gatewayService.ForwardOpenAIFileUpload(c.Request.Context(), account, parsed)
			service.SetOpsLatencyMs(c, service.OpsUpstreamLatencyMsKey, time.Since(forwardStart).Milliseconds())
			if err != nil {
				status := http.StatusBadGateway
				var upstreamErr *service.OpenAIFileUploadUpstreamError
				if errors.As(err, &upstreamErr) && upstreamErr.StatusCode > 0 {
					status = upstreamErr.StatusCode
					reqLog.Warn("openai.files.failed", zap.Int64("account_id", account.ID), zap.Error(err))
					if writeOpenAIFileUploadUpstreamError(c, upstreamErr) {
						return
					}
				} else {
					reqLog.Warn("openai.files.failed", zap.Int64("account_id", account.ID), zap.Error(err))
				}
				h.errorResponse(c, status, "api_error", err.Error())
				return
			}

			reqLog.Info("openai.files.completed", zap.Int64("account_id", account.ID), zap.String("file_id", response.ID), zap.Int64("bytes", response.Bytes))
			c.JSON(http.StatusOK, response)
			return
		case openAIAccountSlotAcquireRetrySelection:
			if errors.Is(acquireErr, errOpenAIAccountSlotProfitVetoed) {
				if !recordOpenAIProfitVeto(failedAccountIDs, account.ID, &profitVetoCount) {
					if advanceFilesBillingGroup(service.ErrNoAvailableAccounts) {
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
				if advanceFilesBillingGroup(acquireErr) {
					continue
				}
				if h.handleOpenAIMultiGroupRouteUnavailable(c, streamStarted) {
					return
				}
				h.handleConcurrencyError(c, acquireErr, "account", streamStarted)
				return
			}
			switchCount++
			reqLog.Warn("openai.files.account_slot_wait_timeout_switching",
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

func shouldReplayOpenAIAccountSlotWaitError(decision service.OpenAIAccountScheduleDecision, err error) bool {
	if !errors.Is(err, service.ErrNoAvailableAccounts) {
		return false
	}
	failureReason := strings.TrimSpace(decision.FailureReason)
	if typedReason, _, ok := service.OpenAIAccountSelectionFailure(err); ok {
		failureReason = typedReason
	}
	switch failureReason {
	case "", errorReasonNoAvailableAccounts, "all_excluded":
		return true
	default:
		return false
	}
}

func writeOpenAIFileUploadUpstreamError(c *gin.Context, upstreamErr *service.OpenAIFileUploadUpstreamError) bool {
	if upstreamErr == nil || upstreamErr.StatusCode <= 0 {
		return false
	}
	if retryAfter := upstreamErr.Header.Get("Retry-After"); retryAfter != "" {
		c.Header("Retry-After", retryAfter)
	}
	if len(upstreamErr.ResponseBody) == 0 || !json.Valid(upstreamErr.ResponseBody) {
		return false
	}
	c.Data(upstreamErr.StatusCode, "application/json", upstreamErr.ResponseBody)
	return true
}
