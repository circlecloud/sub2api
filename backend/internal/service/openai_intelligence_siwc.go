package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/tidwall/gjson"
)

// Prepare the accepted SIWC identity before the round is constructed. Only the
// token provider's expected-epoch refresh may replace its token fields; routing,
// rules, fingerprint bank and sampling policy remain the accepted snapshot.
func (s *OpenAIIntelligenceService) prepareSIWCIntelligenceTarget(ctx context.Context, target IntelligenceAccountTarget) (IntelligenceAccountTarget, error) {
	changed := func() (IntelligenceAccountTarget, error) { return target, intelligenceRunError("target_changed") }
	if s == nil || s.tests == nil || s.accounts == nil || target.Account == nil || !target.Account.IsOpenAISiwc() || target.RequireCompact {
		return changed()
	}
	if target.Target.Identity == "" || target.Target.Identity != intelligenceAccountIdentity(target.Account) {
		return changed()
	}
	fresh, err := s.accounts.GetByID(ctx, target.Account.ID)
	if err != nil || fresh == nil {
		return target, intelligenceRunError("account_unavailable")
	}
	if intelligenceAccountIdentity(fresh) != target.Target.Identity || !sameSIWCIntelligencePolicy(target.Account, fresh, target.Target.Engine) {
		return changed()
	}
	if err := s.siwcIntelligenceConfigurationCurrent(ctx, target, fresh); err != nil {
		return target, err
	}
	provider := s.tests.siwcTestTokenProvider()
	if provider == nil || s.tests.openaiGatewayService == nil {
		return target, intelligenceRunError("transport_unavailable")
	}
	auth, err := provider.GetSIWCAuthSnapshotForExpected(ctx, fresh)
	if err != nil {
		if infraerrors.Reason(err) == "OPENAI_SIWC_CREDENTIAL_CHANGED" {
			return changed()
		}
		return target, intelligenceRunError(intelligenceSIWCAdmissionReason(err))
	}
	if siwcIntelligenceStableIdentity(fresh) != siwcIntelligenceStableIdentity(auth.Account) || !sameSIWCIntelligencePolicy(fresh, auth.Account, target.Target.Engine) {
		return changed()
	}
	actual, err := s.tests.openaiGatewayService.ValidateSIWCModel(ctx, auth.Account, target.Rule.Model)
	if err != nil {
		return target, intelligenceRunError(intelligenceSIWCAdmissionReason(err))
	}
	if actual != target.Target.Model {
		return changed()
	}
	current, err := s.tests.revalidateSIWCProbeAccount(ctx, auth, target.Rule.Model, actual)
	if err != nil {
		return target, intelligenceRunError(intelligenceSIWCAdmissionReason(err))
	}
	if siwcIntelligenceStableIdentity(fresh) != siwcIntelligenceStableIdentity(current) || !sameSIWCIntelligencePolicy(fresh, current, target.Target.Engine) {
		return changed()
	}
	if err := s.siwcIntelligenceConfigurationCurrent(ctx, target, current); err != nil {
		return target, err
	}
	accepted := intelligenceSnapshotAccount(target.Account)
	accepted.Credentials = intelligenceSnapshotAccount(current).Credentials
	if accepted.Extra == nil {
		accepted.Extra = make(map[string]any)
	}
	accepted.Extra[OpenAISiwcModelCatalogExtraKey] = intelligenceSnapshotValue(current.Extra[OpenAISiwcModelCatalogExtraKey])
	accepted.Extra[OpenAISiwcModelCatalogRevisionExtraKey] = intelligenceSnapshotValue(current.Extra[OpenAISiwcModelCatalogRevisionExtraKey])
	target.Account = accepted
	target.Target.Identity = intelligenceAccountIdentity(accepted)
	target.request = &intelligenceRequestSnapshot{accountID: accepted.ID, credential: accepted, siwcAuth: auth}
	return target, nil
}

func siwcIntelligenceStableIdentity(account *Account) string {
	account = intelligenceSnapshotAccount(account)
	for _, key := range []string{"access_token", "refresh_token", "id_token", "expires_at", "expires_in", "_token_version"} {
		delete(account.Credentials, key)
	}
	return intelligenceAccountIdentity(account)
}

func sameSIWCIntelligencePolicy(a, b *Account, engine string) bool {
	a, b = intelligenceAccountForEngine(a, engine), intelligenceAccountForEngine(b, engine)
	return reflect.DeepEqual(intelligenceAccountPolicyValue(a), intelligenceAccountPolicyValue(b)) && IntelligenceAccountActivationRevision(a) == IntelligenceAccountActivationRevision(b)
}

func (s *OpenAIIntelligenceService) siwcIntelligenceConfigurationCurrent(ctx context.Context, target IntelligenceAccountTarget, account *Account) error {
	cfg, err := s.settings.GetOpenAIIntelligenceDetectionConfig(ctx)
	if err != nil {
		return intelligenceRunError("configuration_unavailable")
	}
	cfg = EffectiveIntelligenceConfig(intelligenceAccountForEngine(account, target.Target.Engine), cfg)
	if cfg.engine() != target.Target.Engine || cfg.configRevision() != target.Target.GlobalVersion || cfg.RuleDigest(target.Rule) != target.Target.RuleDigest || IntelligenceAccountActivationRevision(intelligenceAccountForEngine(account, target.Target.Engine)) != target.Target.AccountActivationRevision {
		return intelligenceRunError("target_changed")
	}
	return nil
}

// Keep credential/configuration failures distinct from a real rate-limit stop.
// Only the latter can discard an otherwise empty detection round.
func intelligenceSIWCAdmissionReason(err error) string {
	if errors.Is(err, context.Canceled) {
		return "cancelled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	switch infraerrors.Reason(err) {
	case "OPENAI_SIWC_ACCOUNT_RATE_LIMITED":
		return "account_rate_limited"
	case "OPENAI_SIWC_ACCOUNT_COOLDOWN", "OPENAI_SIWC_SCHEDULING_DISABLED":
		return "account_unavailable"
	case "OPENAI_SIWC_MODEL_NOT_AVAILABLE":
		return "unsupported_model"
	case "OPENAI_SIWC_MODEL_CHANGED", "OPENAI_SIWC_MODEL_CATALOG_UNAVAILABLE", "OPENAI_SIWC_CREDENTIAL_CHANGED", "OPENAI_SIWC_CATALOG_SUPERSEDED", "OPENAI_SIWC_CATALOG_CHANGED":
		return "configuration_changed"
	}
	return "credentials_unavailable"
}

func (r *intelligenceResponse) readSIWC(ctx context.Context, response *http.Response) {
	if err := ValidateOpenAISiwcSSEContentType(response.Header); err != nil {
		r.failure = "invalid_response"
		return
	}
	const maxBody = 4 << 20
	bounded := &io.LimitedReader{R: response.Body, N: maxBody + 1}
	stopRead := context.AfterFunc(ctx, func() { _ = response.Body.Close() })
	defer stopRead()
	terminal, err := ReadOpenAISiwcSSE(ctx, bounded, maxBody, func(payload []byte) error {
		r.consume(payload)
		r.observeNumbers(r.complete)
		if r.failure != "" {
			return errors.New(r.failure)
		}
		return nil
	})
	if bounded.N <= 0 {
		r.failure, r.complete = "response_too_large", false
		return
	}
	if err == nil {
		return
	}
	r.complete = false
	var protocol *OpenAISiwcProtocolError
	if errors.As(err, &protocol) && protocol.Type != "upstream_protocol_error" {
		// A real error status remains authoritative even if usage is malformed.
		r.httpStatus = protocol.StatusCode
	}
	// A failed terminal is never evidence, but validated upstream usage still
	// belongs to the physical request, including workers that finish late.
	if len(terminal) > 0 {
		r.consumeUsage(gjson.ParseBytes(terminal))
	}
	if r.failure != "" {
		return
	}
	r.readError = err
	if protocol != nil {
		if protocol.Type == "upstream_protocol_error" {
			r.failure = "invalid_response"
			return
		}
		// SSE error statuses belong to this probe. They never invoke business
		// H2/429 health observers or clear an existing real account cooldown.
		r.httpStatus = protocol.StatusCode
		r.failure = intelligenceHTTPFailureReason(protocol.StatusCode)
		return
	}
	if errors.Is(err, context.Canceled) {
		r.failure = "cancelled"
	} else {
		r.failure = "stream_error"
	}
}

// Final request parameters must describe the public SIWC wire request. Engine
// defaults that were stripped at the boundary must not survive as null promises.
func intelligenceActualRequestParameters(raw []byte) map[string]any {
	var actual map[string]any
	if jsonErr := json.Unmarshal(raw, &actual); jsonErr != nil {
		return nil
	}
	parameters := make(map[string]any)
	for _, key := range intelligenceWireParameterNames {
		if value, exists := actual[key]; exists {
			parameters[key] = value
		}
	}
	return parameters
}

var intelligenceWireParameterNames = []string{"model", "stream", "store", "temperature", "seed", "reasoning", "reasoning_effort", "max_output_tokens", "max_tokens", "max_completion_tokens", "top_p"}

func intelligenceSIWCRequestValid(raw []byte, model string) bool {
	var body map[string]any
	if decodeOpenAIJSONUseNumber(raw, &body) != nil || body["model"] != model || body["store"] != false || body["stream"] != true {
		return false
	}
	if _, ok := body["input"].([]any); !ok {
		return false
	}
	for _, key := range []string{"previous_response_id", "max_output_tokens", "max_tokens", "max_completion_tokens", "temperature", "top_p", "seed", "client_metadata", "session_id", "conversation_id"} {
		if _, exists := body[key]; exists {
			return false
		}
	}
	return strings.TrimSpace(model) != ""
}
