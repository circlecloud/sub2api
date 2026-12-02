package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/gin-gonic/gin"
)

const openAICodexCreditsScopeKey = "codex_credits_scope"

const OpenAIAllowCreditsExtraKey = "openai_allow_credits"

// SupportsOpenAICodexCredits identifies the main Codex OAuth account, independently
// of whether it has already obtained a usable credit observation.
func SupportsOpenAICodexCredits(account *Account) bool {
	return account != nil && account.Platform == PlatformOpenAI && account.Type == AccountTypeOAuth && !IsOpenAIWebAccount(account) && !account.IsShadow() && account.UpstreamProtocolOrDefault() != UpstreamProtocolExcel && account.QuotaDimensionOrDefault() != QuotaDimensionSpark
}

func allowsOpenAICodexCredits(account *Account) bool {
	if !SupportsOpenAICodexCredits(account) {
		return false
	}
	allowed, _ := account.Extra[OpenAIAllowCreditsExtraKey].(bool)
	return allowed
}

func ValidateOpenAIAllowCreditsExtra(account *Account, extra map[string]any) error {
	value, exists := extra[OpenAIAllowCreditsExtraKey]
	if !exists {
		return nil
	}
	if _, ok := value.(bool); !ok {
		return infraerrors.BadRequest("OPENAI_ALLOW_CREDITS_INVALID", "openai_allow_credits must be a boolean")
	}
	if !SupportsOpenAICodexCredits(account) {
		return infraerrors.BadRequest("OPENAI_ALLOW_CREDITS_UNSUPPORTED", "openai_allow_credits requires a main Codex OAuth account")
	}
	return nil
}

// Scope binds WHAM writes to the request identity and protects observation ordering.
func bindOpenAICodexCreditsSnapshot(account *Account, updates map[string]any) {
	if account == nil || updates == nil {
		return
	}
	if _, ok := updates[openaiQuotaCreditsKey]; !ok {
		return
	}
	updates[openAICodexCreditsScopeKey] = openAICodexCreditsScope(account)
}

func openAICodexCreditsScope(account *Account) string {
	if !SupportsOpenAICodexCredits(account) || account.ID <= 0 {
		return ""
	}
	return openAICodexCreditsScopeForIdentity(account.ID, account.GetChatGPTAccountID(), account.GetOpenAIAccessToken())
}

func openAICodexCreditsScopeForIdentity(accountID int64, identity, token string) string {
	if identity == "" {
		// Some personal accounts omit the workspace ID. Bind observation writes
		// to their credential instead.
		if token == "" {
			return ""
		}
		identity = fmt.Sprintf("token:%x", sha256.Sum256([]byte(token)))
	}
	return strconv.FormatInt(accountID, 10) + ":" + identity
}

var openAICodexBalanceDecimal = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?$`)

// Compare the decimal mantissa directly so tiny balances never underflow to zero.
func openAICodexCreditsBalance(credits *OpenAICredits) (sign int, known bool) {
	if credits == nil || credits.Balance == nil {
		return 0, false
	}
	balance := strings.TrimSpace(*credits.Balance)
	if !openAICodexBalanceDecimal.MatchString(balance) {
		return 0, false
	}
	mantissa := balance
	if exponent := strings.IndexAny(mantissa, "eE"); exponent >= 0 {
		mantissa = mantissa[:exponent]
	}
	for _, digit := range mantissa {
		if digit >= '1' && digit <= '9' {
			if balance[0] == '-' {
				return -1, true
			}
			return 1, true
		}
	}
	return 0, true
}

func openAICodexCreditsBalanceFromExtra(extra map[string]any) (int, bool) {
	raw, err := json.Marshal(extra[openaiQuotaCreditsKey])
	if err != nil {
		return 0, false
	}
	var snapshot struct {
		Credits struct {
			Balance *string `json:"balance"`
		} `json:"credits"`
	}
	if json.Unmarshal(raw, &snapshot) != nil {
		return 0, false
	}
	return openAICodexCreditsBalance(&OpenAICredits{Balance: snapshot.Credits.Balance})
}

func hasOpenAICodexCreditsBalance(account *Account) bool {
	if !allowsOpenAICodexCredits(account) {
		return false
	}
	sign, known := openAICodexCreditsBalanceFromExtra(account.Extra)
	return known && sign > 0
}

type openAICodex429BalanceResult struct {
	sign  int
	known bool
}

func (r openAICodex429BalanceResult) exhausted() bool { return r.known && r.sign <= 0 }

type openAICodex429BalanceContextKey struct{}

type openAICodex429BalanceCall struct {
	once   sync.Once
	result atomic.Pointer[openAICodex429BalanceResult]
}

// A request keeps one result per account identity across its existing retry chain.
func withOpenAICodex429BalanceState(ctx context.Context, c *gin.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Value(openAICodex429BalanceContextKey{}) != nil {
		return ctx
	}
	var state *sync.Map
	if c != nil {
		if value, ok := c.Get("openai_codex_429_balance"); ok {
			state, _ = value.(*sync.Map)
		}
	}
	if state == nil {
		state = &sync.Map{}
		if c != nil {
			c.Set("openai_codex_429_balance", state)
		}
	}
	if c != nil && c.Request != nil {
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), openAICodex429BalanceContextKey{}, state))
	}
	return context.WithValue(ctx, openAICodex429BalanceContextKey{}, state)
}

func (s *RateLimitService) refreshOpenAICodex429Balance(ctx context.Context, account *Account) openAICodex429BalanceResult {
	if !allowsOpenAICodexCredits(account) {
		return openAICodex429BalanceResult{}
	}
	key := openAICodexCreditsScope(account)
	if key == "" {
		key = strconv.FormatInt(account.ID, 10)
	}
	call := &openAICodex429BalanceCall{}
	if state, ok := ctx.Value(openAICodex429BalanceContextKey{}).(*sync.Map); ok {
		value, _ := state.LoadOrStore(key, call)
		call = value.(*openAICodex429BalanceCall)
	}
	call.once.Do(func() {
		result := openAICodex429BalanceResult{}
		defer func() { call.result.Store(&result) }()
		if s == nil || s.openAICodexBalanceRefresh == nil {
			return
		}
		value, _, _ := s.openAICodexBalanceFlight.Do(key, func() (any, error) {
			refreshCtx, cancel := context.WithTimeout(ctx, openAIAccountStateUpdateTimeout)
			defer cancel()
			sign, known := s.openAICodexBalanceRefresh(refreshCtx, account)
			return openAICodex429BalanceResult{sign: sign, known: known}, nil
		})
		result, _ = value.(openAICodex429BalanceResult)
	})
	if result := call.result.Load(); result != nil {
		return *result
	}
	return openAICodex429BalanceResult{}
}

func openAICodex429BalanceForRequest(account *Account, contexts []context.Context) *openAICodex429BalanceResult {
	if len(contexts) == 0 || contexts[0] == nil {
		return nil
	}
	state, ok := contexts[0].Value(openAICodex429BalanceContextKey{}).(*sync.Map)
	if !ok {
		return nil
	}
	key := openAICodexCreditsScope(account)
	if key == "" {
		key = strconv.FormatInt(account.ID, 10)
	}
	if value, ok := state.Load(key); ok {
		return value.(*openAICodex429BalanceCall).result.Load()
	}
	return nil
}
