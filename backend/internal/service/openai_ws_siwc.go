package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// SIWC continuation belongs to one authenticated physical connection. This state
// is deliberately local to the client relay and is never put in the Codex pool
// or response/session sticky stores.
type openAISiwcWSSession struct {
	epoch       string
	responseIDs map[string]struct{}
	model       string
	identity    *openAISiwcRequestIdentity
}

type openAISiwcWSTurn struct {
	payload         []byte
	snapshot        *OpenAISiwcAuthSnapshot
	model           string
	upstreamModel   string
	requestedModel  string
	startedAt       time.Time
	firstByteMs     *int
	firstTokenMs    *int
	requestedEffort *string
	lastUsage       []byte
	responseID      string
	billingID       string
	usageLedger     *openAISiwcUsageLedger
	upstreamStarted bool
}

func (t *openAISiwcWSTurn) result(payload []byte, headers http.Header, completed bool) *OpenAIForwardResult {
	if t == nil || !t.upstreamStarted {
		return nil
	}
	response := gjson.GetBytes(payload, "response")
	if id := response.Get("id").String(); id != "" {
		t.responseID = id
	}
	usage := response.Get("usage")
	if !usage.IsObject() {
		usage = gjson.GetBytes(payload, "usage")
	}
	if usage.IsObject() {
		t.lastUsage = []byte(usage.Raw)
	}
	terminal := gjson.GetBytes(payload, "type").String()
	if terminal == "" && !completed {
		terminal = "response.failed"
	}
	// A handshake ID spans the physical socket. Settlement needs a unique,
	// stable ID for this response turn, including failures without response.id.
	requestID := t.responseID
	if requestID == "" {
		requestID = t.billingID
	}
	result := &OpenAIForwardResult{RequestID: requestID, ResponseID: t.responseID, UpstreamHeaders: headers.Clone(), Model: t.model, UpstreamModel: t.upstreamModel, UpstreamResponseModel: response.Get("model").String(), UpstreamResponseServiceTier: response.Get("service_tier").String(), UpstreamEndpoint: "/v1/responses", Stream: true, OpenAIWSMode: true, UpstreamTerminalEvent: terminal, StreamCompleted: completed, StreamIncomplete: !completed, UpstreamError: !completed, BillableFailure: !completed && len(t.lastUsage) > 0, ResponsesFinalUsageCaptured: len(t.lastUsage) > 0, Duration: time.Since(t.startedAt), FirstByteMs: t.firstByteMs, FirstTokenMs: t.firstTokenMs, RequestedReasoningEffort: t.requestedEffort, siwcUsageLedger: t.usageLedger}
	if len(t.lastUsage) > 0 {
		populateOpenAIUsageFromResponseJSON(append(append([]byte(`{"usage":`), t.lastUsage...), '}'), &result.Usage)
	}
	if effort := gjson.GetBytes(t.payload, "reasoning.effort").String(); effort != "" {
		result.ReasoningEffort = &effort
	}
	if tier := gjson.GetBytes(t.payload, "service_tier").String(); tier != "" {
		result.ServiceTier = &tier
	}
	return result
}

// OpenAISiwcWSAccountFailure distinguishes an upstream failure from local
// client/Key admission rejections when the handler updates account health.
func OpenAISiwcWSAccountFailure(c *gin.Context) bool {
	return c != nil && c.GetBool("openai_siwc_ws_account_failure")
}

func (s *OpenAIGatewayService) validateOpenAISiwcWSModel(ctx context.Context, account, parent *Account, requested, actual string) error {
	mapped, err := s.validateSIWCDispatchModel(ctx, account, parent, requested)
	if err != nil || mapped != actual {
		return siwcParameterError("model", "SIWC model configuration changed before dispatch")
	}
	return nil
}

func openAISiwcWSError(err error) *OpenAISiwcProtocolError {
	var protocol *OpenAISiwcProtocolError
	if errors.As(err, &protocol) {
		return protocol
	}
	if status, typ, code, message := openAIWSKeyAdmissionErrorDetails(err); status != 0 {
		return &OpenAISiwcProtocolError{StatusCode: status, Type: typ, Code: code, Message: message}
	}
	if reason := infraerrors.Reason(err); strings.HasPrefix(reason, "OPENAI_SIWC_") {
		status, body := infraerrors.ToHTTP(err)
		return &OpenAISiwcProtocolError{StatusCode: status, Type: "invalid_request_error", Code: reason, Message: body.Message}
	}
	var closeErr *OpenAIWSClientCloseError
	if errors.As(err, &closeErr) {
		return &OpenAISiwcProtocolError{StatusCode: http.StatusForbidden, Type: "invalid_request_error", Code: "request_rejected", Message: closeErr.Reason()}
	}
	return &OpenAISiwcProtocolError{StatusCode: http.StatusBadGateway, Type: "upstream_protocol_error", Code: "siwc_websocket_error", Message: "SIWC websocket request failed; reconnect with complete input history"}
}

func (s *OpenAIGatewayService) prepareOpenAISiwcWSTurn(ctx context.Context, c *gin.Context, account *Account, session *openAISiwcWSSession, turn int, raw []byte, hooks *OpenAIWSIngressHooks) (*openAISiwcWSTurn, error) {
	if err := validateOpenAIWSClientRequestPayload(ctx, raw); err != nil {
		return nil, err
	}
	typ := gjson.GetBytes(raw, "type").String()
	if typ != "" && typ != "response.create" {
		return nil, siwcParameterError("type", "SIWC websocket requires response.create")
	}
	model := strings.TrimSpace(gjson.GetBytes(raw, "model").String())
	if model == "" {
		model = session.model
	}
	if model == "" {
		return nil, siwcParameterError("model", "model is required in response.create")
	}
	previous := gjson.GetBytes(raw, "previous_response_id")
	if previous.Exists() && previous.Type != gjson.Null {
		if previous.Type != gjson.String {
			return nil, siwcParameterError("previous_response_id", "previous_response_id must be a response ID from this connection")
		}
		if id := previous.String(); id != "" {
			if _, ok := session.responseIDs[id]; !ok {
				return nil, siwcParameterError("previous_response_id", "previous_response_id is not from this authenticated connection; send complete input history")
			}
		}
	}
	startedAt := time.Now()
	if turn == 1 && hooks != nil && !hooks.InitialTurnStartedAt.IsZero() {
		startedAt = hooks.InitialTurnStartedAt
	}
	if hooks != nil {
		if turn > 1 && hooks.ClientGenerationReceived != nil {
			if err := hooks.ClientGenerationReceived(); err != nil {
				return nil, err
			}
		}
		if hooks.TurnStarted != nil {
			hooks.TurnStarted(turn, startedAt)
		}
		if hooks.BeforeRequest != nil {
			if err := hooks.BeforeRequest(turn, raw, model); err != nil {
				return nil, err
			}
		}
	}
	if s.openAITokenProvider == nil {
		return nil, &OpenAISiwcProtocolError{StatusCode: 503, Type: "service_unavailable", Code: "OPENAI_SIWC_AUTH_UNAVAILABLE", Message: "SIWC credential admission is unavailable"}
	}
	snapshot, err := s.openAITokenProvider.GetSIWCAuthSnapshot(ctx, account)
	if err != nil {
		return nil, err
	}
	if session.epoch != "" && session.epoch != snapshot.CredentialEpoch {
		return nil, &OpenAISiwcProtocolError{StatusCode: 409, Type: "invalid_request_error", Code: "OPENAI_SIWC_CREDENTIAL_CHANGED", Message: "SIWC credentials changed; reconnect with complete input history"}
	}
	if hooks != nil {
		if hooks.SIWCAccountSnapshot != nil {
			hooks.SIWCAccountSnapshot(snapshot.Account)
		}
		if hooks.BeforeTurn != nil {
			if err := hooks.BeforeTurn(turn); err != nil {
				return nil, err
			}
		}
	}
	requestModel := model
	if hooks != nil && hooks.MapRequestModel != nil {
		mapped, mapErr := hooks.MapRequestModel(turn, model)
		if mapErr != nil {
			return nil, mapErr
		}
		if strings.TrimSpace(mapped) != "" {
			requestModel = mapped
		}
	}
	modelCtx := withLoadedSIWCModelSettings(ctx, s.settingService)
	latest, parent, err := s.openAITokenProvider.revalidateSIWCAuthSnapshot(ctx, snapshot, true)
	if err != nil {
		return nil, err
	}
	actual, err := s.validateSIWCDispatchModel(modelCtx, latest, parent, requestModel)
	if err != nil {
		return nil, err
	}
	requestedEffort := CanonicalRequestedReasoningEffort(raw, model)
	payload, err := applyOpenAIWSReasoningEffortPolicy(raw, hooks)
	if err != nil {
		return nil, err
	}
	payload, err = sjson.SetBytes(payload, "model", actual)
	if err != nil {
		return nil, err
	}
	payload, err = sjson.SetBytes(payload, "type", "response.create")
	if err != nil {
		return nil, err
	}
	payload, blocked, err := s.applyOpenAIFastPolicyToWSResponseCreate(ctx, snapshot.Account, actual, payload)
	if err != nil {
		return nil, err
	}
	if blocked != nil {
		return nil, NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, blocked.Message, blocked)
	}
	// Run last, after every policy and model rewrite, preserving full tool input.
	payload, err = NormalizeOpenAISiwcRequest(payload, OpenAISiwcWebSocketRequest)
	if err != nil {
		return nil, err
	}
	if gjson.GetBytes(payload, "model").String() != actual || gjson.GetBytes(payload, "type").String() != "response.create" {
		return nil, siwcParameterError("body", "conflicting websocket request fields")
	}
	if id := gjson.GetBytes(payload, "previous_response_id").String(); id != "" {
		if _, ok := session.responseIDs[id]; !ok {
			return nil, siwcParameterError("previous_response_id", "previous_response_id is not from this authenticated connection; send complete input history")
		}
	}
	latest, parent, err = s.openAITokenProvider.revalidateSIWCAuthSnapshot(ctx, snapshot, true)
	if err != nil {
		return nil, err
	}
	if err := s.validateOpenAISiwcWSModel(modelCtx, latest, parent, requestModel, actual); err != nil {
		return nil, err
	}
	if s.isOpenAIAccountRequestRuntimeBlockedWithContext(ctx, latest, actual, false) || latest.isModelRateLimitedWithContext(ctx, actual) {
		return nil, &OpenAISiwcProtocolError{StatusCode: 429, Type: "rate_limit_error", Code: "OPENAI_SIWC_ACCOUNT_COOLDOWN", Message: "SIWC account or model is temporarily unavailable"}
	}
	if session.identity == nil {
		identity := newOpenAISiwcRequestIdentity(getAPIKeyIDFromContext(c), snapshot)
		session.identity = &identity
	}
	originalCacheKey, err := readOpenAISiwcOriginalPromptCacheKey(raw)
	if err != nil {
		return nil, err
	}
	payload, err = session.identity.isolatePromptCacheKeyWithOriginal(payload, &originalCacheKey)
	if err != nil {
		return nil, err
	}
	SetOpsUpstreamModel(c, actual)
	return &openAISiwcWSTurn{payload: payload, snapshot: snapshot, model: model, upstreamModel: actual, requestedModel: requestModel, startedAt: startedAt, requestedEffort: requestedEffort, billingID: "siwc_ws_" + uuid.NewString(), usageLedger: newOpenAISiwcUsageLedger(latest, parent)}, nil
}

// proxyOpenAISiwcWebSocket owns one upstream socket until the client leaves.
// Once authentication or inference starts, any failure is a terminal event;
// no code in this path generates a replay payload or an HTTP fallback.
func (s *OpenAIGatewayService) proxyOpenAISiwcWebSocket(ctx context.Context, c *gin.Context, client *coderws.Conn, account *Account, first []byte, hooks *OpenAIWSIngressHooks, writeClient func(context.Context, coderws.MessageType, []byte) error) (returnErr error) {
	markOpenAISiwcRequest(c, OpenAISiwcWebSocketRequest, first)
	BeginOpsStreamTurn(c, 1)
	clientLifecycleCtx := context.WithoutCancel(ctx)
	if hooks != nil && hooks.ClientLifecycleContext != nil {
		clientLifecycleCtx = hooks.ClientLifecycleContext
	}
	clientReadCtx, cancelClientRead := context.WithCancel(clientLifecycleCtx)
	defer cancelClientRead()
	requestDone := proxyPoolRequestDone(ctx)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ctx = withProxyPoolRequestDone(ctx, requestDone)
	session := &openAISiwcWSSession{responseIDs: map[string]struct{}{}}
	releaseProxy := func() {}
	defer func() { releaseProxy() }()
	var upstream openAIWSClientConn
	upstreamClosed := false
	closeUpstream := func() {
		if upstream != nil && !upstreamClosed {
			upstreamClosed = true
			if closer, ok := upstream.(openAIWSForceCloser); ok {
				_ = closer.CloseNow()
			} else {
				_ = upstream.Close()
			}
		}
	}
	defer closeUpstream()
	write := func(payload []byte) error {
		writeCtx, done := newOpenAIWSDownstreamWriteContext(ctx, hooks, s.openAIWSWriteTimeout())
		defer done()
		return writeClient(writeCtx, coderws.MessageText, payload)
	}
	turn := 1
	var current *openAISiwcWSTurn
	turnOpen := true
	finish := func(result *OpenAIForwardResult, err error) {
		if !turnOpen {
			return
		}
		turnOpen = false
		if result != nil {
			result.UpstreamErrorCause = err
		}
		if hooks != nil && hooks.AfterTurn != nil {
			hooks.AfterTurn(turn, result, err)
		}
	}
	var responseHeaders http.Header
	var terminalPayload []byte
	upstreamFailure := false
	c.Set("openai_siwc_ws_account_failure", false)
	defer func() {
		if turnOpen {
			finish(current.result(terminalPayload, responseHeaders, false), returnErr)
		}
	}()
	// A canceled coder/websocket Read closes the physical client socket. Keep
	// that reader alive through an execution-lease failure until this terminal
	// event and close handshake finish, then cancel its independent read context.
	defer func() {
		if ctx.Err() == nil || OpenAIWSTerminationHandled(returnErr) {
			return
		}
		c.Set("openai_siwc_ws_account_failure", false)
		finish(current.result(terminalPayload, responseHeaders, false), ctx.Err())
		cause := context.Cause(ctx)
		code, message := "", ""
		if errors.Is(cause, ErrKeyAdmissionUnavailable) {
			_, _, code, message = openAIWSKeyAdmissionErrorDetails(cause)
		} else if errors.Is(cause, ErrOpenAIWSIngressLeaseLost) {
			code, message = "websocket_ingress_lease_lost", "WebSocket ingress capacity lease lost; please reconnect"
		}
		if code == "" || clientLifecycleCtx.Err() != nil {
			return
		}
		MarkOpsStreamErrorValue(c, OpsStreamError{ErrType: "service_unavailable", Code: code, Message: message, IntendedStatus: 503, RequestScoped: true})
		payload, _ := json.Marshal(gin.H{"type": "response.failed", "response": gin.H{"status": "failed", "error": gin.H{"type": "service_unavailable", "code": code, "message": message}}})
		writeCtx, done := context.WithTimeout(clientLifecycleCtx, s.openAIWSWriteTimeout())
		_ = writeClient(writeCtx, coderws.MessageText, payload)
		done()
		_ = client.Close(coderws.StatusTryAgainLater, message)
		returnErr = &openAIWSTerminationHandledError{NewOpenAIWSClientCloseError(coderws.StatusTryAgainLater, message, cause)}
	}()
	fail := func(err error) error {
		if ctx.Err() != nil {
			upstreamFailure = false
			c.Set("openai_siwc_ws_account_failure", false)
			return ctx.Err()
		}
		protocol := openAISiwcWSError(err)
		opsMessage := protocol.Message
		if IsOpenAISiwcEligibilityError(err) {
			upstreamFailure = false
			opsMessage = siwcNotEligibleCode
		}
		s.pauseOpenAISiwcUsageLimit(ctx, account, protocol)
		status := coderws.StatusPolicyViolation
		if protocol.StatusCode == 429 || protocol.StatusCode == 503 {
			status = coderws.StatusTryAgainLater
		} else if protocol.StatusCode >= 500 {
			status = coderws.StatusInternalError
		}
		c.Set("openai_siwc_ws_account_failure", upstreamFailure)
		MarkOpsStreamErrorValue(c, OpsStreamError{ErrType: protocol.Type, Code: protocol.Code, Message: opsMessage, IntendedStatus: protocol.StatusCode, CountTowardsSLA: upstreamFailure, RequestScoped: !upstreamFailure})
		finish(current.result(terminalPayload, responseHeaders, false), err)
		payload, _ := json.Marshal(gin.H{"type": "response.failed", "response": gin.H{"status": "failed", "error": gin.H{"type": protocol.Type, "code": protocol.Code, "param": protocol.Param, "message": protocol.Message, "request_id": protocol.RequestID}}})
		_ = write(payload)
		_ = client.Close(status, "SIWC websocket request ended; reconnect with complete input history")
		return &openAIWSTerminationHandledError{NewOpenAIWSClientCloseError(status, protocol.Message, err)}
	}
	type frame struct {
		payload []byte
		err     error
	}
	clientFrames := make(chan frame, 1)
	// Read during admission and dialing as well, so client cancellation stops
	// model discovery, queue waits and a pending handshake promptly.
	relayCtx := ctx
	go func() {
		for {
			_, payload, err := client.Read(clientReadCtx)
			select {
			case clientFrames <- frame{payload, err}:
			case <-relayCtx.Done():
				return
			}
			if err != nil {
				cancel()
				return
			}
		}
	}()
	if s.openAITokenProvider == nil {
		return fail(&OpenAISiwcProtocolError{StatusCode: 503, Type: "service_unavailable", Code: "OPENAI_SIWC_AUTH_UNAVAILABLE", Message: "SIWC credential admission is unavailable"})
	}
	proxyCtx, release, err := s.prepareSIWCProxyRequest(ctx, account)
	if err != nil {
		return fail(err)
	}
	releaseProxy = release
	ctx = proxyCtx
	current, err = s.prepareOpenAISiwcWSTurn(ctx, c, account, session, turn, first, hooks)
	if err != nil {
		return fail(err)
	}
	wsURL, err := s.buildOpenAIResponsesWSURL(current.snapshot.Account)
	if err != nil {
		return fail(err)
	}
	proxyURL, err := s.ResolveAccountProxyURL(ctx, current.snapshot.Account, wsURL)
	if err != nil {
		return fail(err)
	}
	headers, err := BuildOpenAISiwcHeaders(current.snapshot.AccessToken, c.Request.Header)
	if err != nil {
		return fail(err)
	}
	if session.identity != nil {
		if sessionID := session.identity.sessionID(c.Request.Header); sessionID != "" {
			headers.Set("Session-Id", sessionID)
		}
	}
	// Proxy resolution and a slow handshake must not authorize stale credentials.
	if _, err = s.openAITokenProvider.RevalidateSIWCAuthSnapshot(ctx, current.snapshot, true); err != nil {
		return fail(err)
	}
	if err := adoptSIWCWebSocketProxyLease(ctx); err != nil {
		return fail(err)
	}
	dialCtx, stopDial := context.WithTimeout(WithHTTPUpstreamRedirectsDisabled(ctx), s.openAIWSDialTimeout())
	var status int
	upstream, status, responseHeaders, err = s.getOpenAIWSPassthroughDialer().Dial(dialCtx, wsURL, headers, proxyURL)
	stopDial()
	if err != nil {
		closeUpstream()
		abandonSIWCWebSocketProxyLease(ctx)
		upstreamFailure = ctx.Err() == nil
		if status >= 400 {
			body := OpenAIWSResponseBody(err)
			var handshake *openAIWSHandshakeError
			if len(body) == 0 && errors.As(err, &handshake) && handshake != nil {
				body = handshake.Body
			}
			return fail(ParseOpenAISiwcError(status, body, responseHeaders))
		}
		return fail(err)
	}
	if upstream == nil {
		abandonSIWCWebSocketProxyLease(ctx)
		return fail(errors.New("SIWC websocket dial returned no connection"))
	}
	session.epoch = current.snapshot.CredentialEpoch
	modelCtx := withLoadedSIWCModelSettings(ctx, s.settingService)
	latest, parent, err := s.openAITokenProvider.revalidateSIWCAuthSnapshot(ctx, current.snapshot, true)
	if err != nil {
		return fail(err)
	}
	if err := s.validateOpenAISiwcWSModel(modelCtx, latest, parent, current.requestedModel, current.upstreamModel); err != nil {
		return fail(err)
	}
	current.usageLedger = newOpenAISiwcUsageLedger(latest, parent)
	writeUpstream := func(payload []byte) error {
		writeCtx, done := context.WithTimeout(ctx, s.openAIWSWriteTimeout())
		defer done()
		if conn, ok := upstream.(interface {
			WriteFrame(context.Context, coderws.MessageType, []byte) error
		}); ok {
			return conn.WriteFrame(writeCtx, coderws.MessageText, payload)
		}
		return upstream.WriteJSON(writeCtx, json.RawMessage(payload))
	}
	if err := writeUpstream(current.payload); err != nil {
		upstreamFailure = ctx.Err() == nil
		return fail(err)
	}
	current.upstreamStarted = true
	upstreamFrames := make(chan frame, 1)
	// Readers never touch Gin or admission state. Cancellation and socket close
	// terminate both readers even when the opposite peer is idle.
	go func() {
		for {
			payload, err := upstream.ReadMessage(ctx)
			select {
			case upstreamFrames <- frame{payload, err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	readTimeout := time.NewTimer(s.openAIWSReadTimeout())
	defer readTimeout.Stop()
	timeoutC := readTimeout.C
	// Bound the lifetime of idle authenticated sockets after revoke/rotation.
	// Each new turn separately checks its ledger binding before sending.
	authCheck := time.NewTicker(5 * time.Second)
	defer authCheck.Stop()
	resetTimeout := func(duration time.Duration) {
		if !readTimeout.Stop() {
			select {
			case <-readTimeout.C:
			default:
			}
		}
		timeoutC = nil
		if duration > 0 {
			readTimeout.Reset(duration)
			timeoutC = readTimeout.C
		}
	}
	for {
		select {
		case <-ctx.Done():
			finish(current.result(nil, responseHeaders, false), ctx.Err())
			return ctx.Err()
		case <-authCheck.C:
			if _, err := s.openAITokenProvider.revalidateSIWCChildAuthSnapshot(ctx, current.snapshot, true); err != nil {
				return fail(err)
			}
		case <-timeoutC:
			if !turnOpen {
				return nil
			}
			upstreamFailure = true
			return fail(siwcStreamProtocolError("SIWC websocket ended before response.completed"))
		case incoming := <-clientFrames:
			if incoming.err != nil {
				finish(current.result(nil, responseHeaders, false), incoming.err)
				return incoming.err
			}
			if turnOpen {
				return fail(siwcParameterError("type", "wait for response.completed before sending another response.create"))
			}
			turn++
			BeginOpsStreamTurn(c, turn)
			turnOpen = true
			terminalPayload = nil
			upstreamFailure = false
			c.Set("openai_siwc_ws_account_failure", false)
			current, err = s.prepareOpenAISiwcWSTurn(ctx, c, account, session, turn, incoming.payload, hooks)
			if err != nil {
				return fail(err)
			}
			if err := writeUpstream(current.payload); err != nil {
				upstreamFailure = ctx.Err() == nil
				return fail(err)
			}
			current.upstreamStarted = true
			resetTimeout(s.openAIWSReadTimeout())
		case incoming := <-upstreamFrames:
			upstreamFailure = ctx.Err() == nil
			if incoming.err != nil {
				if !turnOpen {
					return fail(siwcStreamProtocolError("SIWC authenticated connection closed; reconnect with complete input history"))
				}
				return fail(siwcStreamProtocolError("SIWC websocket ended before response.completed"))
			}
			payload := incoming.payload
			if !gjson.ValidBytes(payload) || !gjson.ParseBytes(payload).IsObject() {
				return fail(siwcStreamProtocolError("SIWC websocket returned an invalid JSON event"))
			}
			typ := gjson.GetBytes(payload, "type").String()
			if typ == "" || typ == "response.done" {
				return fail(siwcStreamProtocolError("SIWC websocket requires response.completed"))
			}
			responseID := gjson.GetBytes(payload, "response.id").String()
			if responseID == "" {
				responseID = gjson.GetBytes(payload, "response_id").String()
			}
			if responseID != "" {
				if _, completed := session.responseIDs[responseID]; completed {
					return fail(siwcStreamProtocolError("SIWC websocket repeated a completed response ID"))
				}
				if turnOpen && current.responseID != "" && current.responseID != responseID {
					return fail(siwcStreamProtocolError("SIWC websocket response ID changed within an active turn"))
				}
			}
			if turnOpen && responseID != "" {
				current.responseID = responseID
			}
			if typ == "error" || typ == "response.error" || typ == "response.failed" || typ == "response.incomplete" || typ == "response.cancelled" {
				terminalPayload = payload
				return fail(ParseOpenAISiwcError(0, payload, responseHeaders))
			}
			if usage := gjson.GetBytes(payload, "response.usage"); turnOpen && usage.IsObject() {
				current.lastUsage = []byte(usage.Raw)
			}
			if !turnOpen {
				if typ != "rate_limits.updated" {
					return fail(siwcStreamProtocolError("SIWC websocket sent an event outside an active response"))
				}
				if err := write(payload); err != nil {
					return err
				}
				upstreamFailure = false
				continue
			}
			if current.firstByteMs == nil {
				elapsed := int(time.Since(current.startedAt).Milliseconds())
				current.firstByteMs = &elapsed
			}
			if current.firstTokenMs == nil && isOpenAIWSTokenEvent(typ) {
				elapsed := int(time.Since(current.startedAt).Milliseconds())
				current.firstTokenMs = &elapsed
			}
			if typ == "response.completed" {
				if err := ValidateOpenAISiwcCompletedEvent(payload); err != nil {
					return fail(err)
				}
				id := gjson.GetBytes(payload, "response.id").String()
				if id == "" {
					return fail(siwcStreamProtocolError("SIWC completed response is missing its ID"))
				}
				result := current.result(payload, responseHeaders, true)
				session.responseIDs[id] = struct{}{}
				session.model = current.model
				// Completed usage belongs to this physical request even if the final
				// downstream write loses a race with the client's disconnect.
				finish(result, nil)
			}
			if err := write(replaceOpenAIWSMessageModel(payload, current.upstreamModel, current.model)); err != nil {
				finish(current.result(nil, responseHeaders, false), err)
				return err
			}
			upstreamFailure = false
			if turnOpen {
				resetTimeout(s.openAIWSReadTimeout())
			} else {
				resetTimeout(s.openAIWSIngressInterTurnIdleTimeout())
			}
		}
	}
}
