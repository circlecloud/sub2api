package openaisentinel

import (
	"bytes"
	"context"
	"crypto/sha3"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	DefaultUserAgent    = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36 Edg/143.0.0.0"
	DefaultDiff         = "0fffff"
	DefaultBaseURL      = "https://sentinel.openai.com"
	DefaultFrameVersion = "20260219f9f6"
)

const (
	proofTokenPrefix      = "gAAAAAB"
	proofTokenMaxAttempts = 100000
	proofTokenNonceIndex  = 3
	proofTokenMaxHexLen   = 128

	chatGPTPageURL     = "https://chatgpt.com/"
	chatGPTLanguage    = "en"
	chatGPTLocale      = "en-US"
	chatGPTWebMarker   = ""
	chatGPTImageMarker = "dpl=openai-images"
)

type ChatGPTWebTurnstileChallenge struct {
	Required bool   `json:"required"`
	DX       string `json:"dx"`
	Bytecode string `json:"bytecode"`
	Token    string `json:"token"`
	SiteKey  string `json:"sitekey"`
	Action   string `json:"action"`
	CData    string `json:"cdata"`
}

func (c ChatGPTWebTurnstileChallenge) ChallengeData() string {
	if value := strings.TrimSpace(c.DX); value != "" {
		return value
	}
	return strings.TrimSpace(c.Bytecode)
}

func (c *ChatGPTWebTurnstileChallenge) UnmarshalJSON(data []byte) error {
	type challengeJSON struct {
		Required bool   `json:"required"`
		DX       string `json:"dx"`
		Bytecode string `json:"bytecode"`
		Token    string `json:"token"`
		SiteKey  string `json:"sitekey"`
		SiteKey2 string `json:"site_key"`
		Action   string `json:"action"`
		CData    string `json:"cdata"`
	}
	var raw challengeJSON
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	c.Required = raw.Required
	c.DX = raw.DX
	c.Bytecode = raw.Bytecode
	c.Token = raw.Token
	c.SiteKey = strings.TrimSpace(raw.SiteKey)
	if c.SiteKey == "" {
		c.SiteKey = strings.TrimSpace(raw.SiteKey2)
	}
	c.Action = raw.Action
	c.CData = raw.CData
	return nil
}

type ChatGPTWebTurnstileSolver interface {
	SolveChatGPTWebTurnstile(ctx context.Context, challenge ChatGPTWebTurnstileChallenge, userAgent string) (string, error)
}

func ResolveChatGPTWebTurnstileToken(ctx context.Context, challenge ChatGPTWebTurnstileChallenge, userAgent string, solver ChatGPTWebTurnstileSolver) (string, error) {
	challenge.DX = strings.TrimSpace(challenge.DX)
	challenge.Bytecode = strings.TrimSpace(challenge.Bytecode)
	challenge.Token = strings.TrimSpace(challenge.Token)
	challenge.SiteKey = strings.TrimSpace(challenge.SiteKey)
	challenge.Action = strings.TrimSpace(challenge.Action)
	challenge.CData = strings.TrimSpace(challenge.CData)
	userAgent = strings.TrimSpace(userAgent)

	if !challenge.Required {
		return "", nil
	}
	if challenge.Token != "" {
		return challenge.Token, nil
	}
	if challenge.ChallengeData() == "" {
		return "", errors.New("turnstile challenge requires dx or bytecode")
	}
	if solver == nil {
		return "", errors.New("turnstile solver is required")
	}
	token, err := solver.SolveChatGPTWebTurnstile(ctx, challenge, userAgent)
	if err != nil {
		return "", fmt.Errorf("turnstile solver failed: %w", err)
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return "", errors.New("turnstile solver returned empty token")
	}
	return token, nil
}

func BuildHeader(did, flow, token string) string {
	rawToken := strings.TrimSpace(token)

	var raw map[string]any
	if err := json.Unmarshal([]byte(rawToken), &raw); err == nil && hasSentinelTokenField(raw) {
		var id any = did
		if _, ok := raw["id"]; ok {
			id = raw["id"]
		}
		var flowValue any = flow
		if _, ok := raw["flow"]; ok {
			flowValue = raw["flow"]
		}
		return marshalSentinelHeader(
			pythonTruthyStringValue(raw["p"]),
			pythonTruthyStringValue(raw["t"]),
			pythonTruthyStringValue(raw["c"]),
			strings.TrimSpace(pythonStringValue(id)),
			strings.TrimSpace(pythonStringValue(flowValue)),
		)
	}

	return marshalSentinelHeader("", "", rawToken, did, flow)
}

func Endpoints(baseURL string) (origin, reqURL, frameURL string) {
	origin = normalizeBaseURL(baseURL)
	return origin, origin + "/backend-api/sentinel/req", origin + "/backend-api/sentinel/frame.html?sv=" + DefaultFrameVersion
}

func BuildRequestPayload(did, flow, userAgent string) map[string]any {
	return map[string]any{
		"p":    GenerateRequirementsToken(userAgent),
		"id":   strings.TrimSpace(did),
		"flow": strings.TrimSpace(flow),
	}
}

func BuildNoAuthRequestPayload(did, flow string) map[string]any {
	return map[string]any{
		"p":    "",
		"id":   strings.TrimSpace(did),
		"flow": strings.TrimSpace(flow),
	}
}

func GenerateRequirementsToken(userAgent string) string {
	config := buildSentinelConfig(userAgent)
	answer, solved := GenerateChallengeAnswer(strconv.FormatInt(time.Now().UnixNano(), 10), DefaultDiff, config)
	if solved {
		return "gAAAAAC" + answer
	}
	return ""
}

// GenerateRequirementsTokenAt uses the supplied instant and location for image requests.
func GenerateRequirementsTokenAt(userAgent string, now time.Time, location *time.Location) string {
	config := buildSentinelConfigAt(userAgent, now, sentinelDateAt(now, location))
	answer, solved := GenerateChallengeAnswer(strconv.FormatInt(now.UnixNano(), 10), DefaultDiff, config)
	if solved {
		return "gAAAAAC" + answer
	}
	return ""
}

func sentinelDateAt(now time.Time, location *time.Location) string {
	if location == nil {
		location = time.UTC
	}
	return now.In(location).Format("Mon Jan 02 2006 15:04:05 GMT-0700")
}

func GenerateChallengeAnswer(seed string, difficulty string, config []any) (string, bool) {
	if len(config) < 11 {
		return "", false
	}
	diffBytes, err := hex.DecodeString(strings.TrimSpace(difficulty))
	if err != nil {
		return "", false
	}
	p1 := []byte(jsonCompactSlice(config[:3], true))
	p2 := []byte(jsonCompactSlice(config[4:9], false))
	p3 := []byte(jsonCompactSlice(config[10:], false))
	seedBytes := []byte(seed)

	for i := 0; i < 100000; i++ {
		payload := fmt.Sprintf("%s%d,%s,%d,%s", p1, i, p2, i>>1, p3)
		encoded := base64.StdEncoding.EncodeToString([]byte(payload))
		sum := sha3.Sum512(append(seedBytes, []byte(encoded)...))
		if bytes.Compare(sum[:len(diffBytes)], diffBytes) <= 0 {
			return encoded, true
		}
	}
	return "", false
}

func GenerateProofToken(required bool, seed string, difficulty string, userAgent string) string {
	seed = strings.TrimSpace(seed)
	difficulty = strings.TrimSpace(difficulty)
	if !required || seed == "" || difficulty == "" {
		return ""
	}
	if encoded, solved := solveProofToken(seed, difficulty, buildProofPayload(seed, userAgent, chatGPTImageMarker)); solved {
		return proofTokenPrefix + encoded
	}
	return proofTokenFallback(seed)
}

// GenerateProofTokenAt uses the supplied instant and location for image requests.
func GenerateProofTokenAt(required bool, seed, difficulty, userAgent string, now time.Time, location *time.Location) string {
	seed = strings.TrimSpace(seed)
	difficulty = strings.TrimSpace(difficulty)
	if !required || seed == "" || difficulty == "" {
		return ""
	}
	payload := buildProofPayloadWithDate(seed, userAgent, chatGPTImageMarker, sentinelDateAt(now, location))
	if encoded, solved := solveProofToken(seed, difficulty, payload); solved {
		return proofTokenPrefix + encoded
	}
	return proofTokenFallback(seed)
}

func GenerateChatGPTWebProofToken(required bool, seed string, difficulty string, userAgent string) string {
	seed = strings.TrimSpace(seed)
	difficulty = strings.TrimSpace(difficulty)
	if !required || seed == "" || difficulty == "" {
		return ""
	}
	if encoded, solved := solveProofToken(seed, difficulty, buildProofPayload(seed, userAgent, chatGPTWebMarker)); solved {
		return proofTokenPrefix + encoded
	}
	return proofTokenFallback(seed)
}

func buildProofPayload(seed, userAgent, marker string) []any {
	return buildProofPayloadWithDate(seed, userAgent, marker, time.Now().UTC().Format(time.RFC1123))
}

func buildProofPayloadWithDate(seed, userAgent, marker, date string) []any {
	return []any{
		proofScreen(seed),
		date,
		nil,
		0,
		coalesceString(strings.TrimSpace(userAgent), DefaultUserAgent),
		chatGPTPageURL,
		marker,
		chatGPTLanguage,
		chatGPTLocale,
		nil,
		"plugins[object PluginArray]",
		"_reactListening",
		"alert",
	}
}

func proofScreen(seed string) int {
	if len(seed)%2 == 0 {
		return 4010
	}
	return 3008
}

func solveProofToken(seed, difficulty string, payload []any) (string, bool) {
	if len(payload) <= proofTokenNonceIndex || len(difficulty) > proofTokenMaxHexLen {
		return "", false
	}
	payload = append([]any(nil), payload...)
	diffLen := len(difficulty)
	for i := 0; i < proofTokenMaxAttempts; i++ {
		payload[proofTokenNonceIndex] = i
		raw, _ := json.Marshal(payload)
		encoded := base64.StdEncoding.EncodeToString(raw)
		sum := sha3.Sum512([]byte(seed + encoded))
		sumHex := hex.EncodeToString(sum[:])
		if strings.Compare(sumHex[:diffLen], difficulty) <= 0 {
			return encoded, true
		}
	}
	return "", false
}

func proofTokenFallback(seed string) string {
	fallbackBase := base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf("%q", seed)))
	return proofTokenPrefix + "wQ8Lk5FbGpA2NcR9dShT6gYjU7VxZ4D" + fallbackBase
}

func buildSentinelConfig(userAgent string) []any {
	now := time.Now()
	return buildSentinelConfigAt(userAgent, now, now.UTC().Format(time.RFC1123))
}

func buildSentinelConfigAt(userAgent string, now time.Time, date string) []any {
	return []any{
		"core" + strconv.Itoa(3008),
		date,
		nil,
		0.123456,
		coalesceString(strings.TrimSpace(userAgent), DefaultUserAgent),
		nil,
		"prod-openai-images",
		"en-US",
		"en-US,en",
		0,
		"navigator.webdriver",
		"location",
		"document.body",
		float64(now.UnixMilli()) / 1000,
		uuid.NewString(),
		"",
		8,
		now.Unix(),
	}
}

func jsonCompactSlice(values []any, trimSuffixComma bool) string {
	raw, _ := json.Marshal(values)
	text := string(raw)
	if trimSuffixComma {
		return strings.TrimSuffix(text, "]")
	}
	return strings.TrimPrefix(text, "[")
}

func hasSentinelTokenField(payload map[string]any) bool {
	if payload == nil {
		return false
	}
	_, hasC := payload["c"]
	_, hasP := payload["p"]
	_, hasT := payload["t"]
	return hasC || hasP || hasT
}

func marshalSentinelHeader(p, t, c, id, flow string) string {
	raw, _ := json.Marshal(struct {
		P    string `json:"p"`
		T    string `json:"t"`
		C    string `json:"c"`
		ID   string `json:"id"`
		Flow string `json:"flow"`
	}{
		P:    p,
		T:    t,
		C:    c,
		ID:   id,
		Flow: flow,
	})
	return string(raw)
}

func normalizeBaseURL(baseURL string) string {
	candidate := strings.TrimSpace(baseURL)
	if candidate == "" {
		candidate = DefaultBaseURL
	}
	if !strings.Contains(candidate, "://") {
		candidate = "https://" + strings.TrimLeft(candidate, "/")
	}
	candidate = strings.TrimRight(candidate, "/")
	parsed, err := url.Parse(candidate)
	if err != nil {
		return DefaultBaseURL
	}
	scheme := parsed.Scheme
	if scheme == "" {
		scheme = "https"
	}
	netloc := parsed.Host
	if netloc == "" {
		netloc = parsed.Path
	}
	if strings.TrimSpace(netloc) == "" {
		return DefaultBaseURL
	}
	return strings.TrimRight(scheme+"://"+netloc, "/")
}

func pythonTruthyStringValue(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		if v == "" {
			return ""
		}
		return v
	case bool:
		if !v {
			return ""
		}
		return "True"
	case float64:
		if v == 0 {
			return ""
		}
		return fmt.Sprint(v)
	case int:
		if v == 0 {
			return ""
		}
		return fmt.Sprint(v)
	default:
		return fmt.Sprint(v)
	}
}

func pythonStringValue(value any) string {
	if value == nil {
		return "None"
	}
	return fmt.Sprint(value)
}

func coalesceString(value, fallback string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return fallback
	}
	return value
}
