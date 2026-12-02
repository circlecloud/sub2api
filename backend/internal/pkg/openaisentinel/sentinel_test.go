package openaisentinel

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestBuildHeaderWrapsRawToken(t *testing.T) {
	header := BuildHeader(" did-123 ", " authorize_continue ", " raw-token ")

	var got map[string]string
	if err := json.Unmarshal([]byte(header), &got); err != nil {
		t.Fatalf("header is not json: %v", err)
	}
	want := map[string]string{
		"p":    "",
		"t":    "",
		"c":    "raw-token",
		"id":   " did-123 ",
		"flow": " authorize_continue ",
	}
	if len(got) != len(want) {
		t.Fatalf("header key count = %d, want %d: %s", len(got), len(want), header)
	}
	for key, wantValue := range want {
		if got[key] != wantValue {
			t.Fatalf("header[%s] = %q, want %q; full=%s", key, got[key], wantValue, header)
		}
	}
}

func TestBuildHeaderNormalizesJSONToken(t *testing.T) {
	raw := `{"flow":" stale-flow ","extra":"ignored","t":"turnstile-token","c":"challenge-token","id":" old-did ","p":"proof-token"}`
	header := BuildHeader("did-456", "email_otp_validate", raw)

	if header != `{"p":"proof-token","t":"turnstile-token","c":"challenge-token","id":"old-did","flow":"stale-flow"}` {
		t.Fatalf("header = %s", header)
	}
}

func TestBuildHeaderMatchesPythonFalsyTokenFields(t *testing.T) {
	header := BuildHeader("did", "flow", `{"p":0,"t":false,"c":null,"id":null,"flow":" custom "}`)

	if header != `{"p":"","t":"","c":"","id":"None","flow":"custom"}` {
		t.Fatalf("header = %s", header)
	}
}

func TestEndpointsDefaultsAndNormalizesBaseURL(t *testing.T) {
	origin, reqURL, frameURL := Endpoints("")
	if origin != "https://sentinel.openai.com" {
		t.Fatalf("origin = %q", origin)
	}
	if reqURL != "https://sentinel.openai.com/backend-api/sentinel/req" {
		t.Fatalf("reqURL = %q", reqURL)
	}
	if frameURL != "https://sentinel.openai.com/backend-api/sentinel/frame.html?sv=20260219f9f6" {
		t.Fatalf("frameURL = %q", frameURL)
	}

	origin, _, _ = Endpoints("sentinel.openai.com/")
	if origin != "https://sentinel.openai.com" {
		t.Fatalf("normalized origin = %q", origin)
	}
}

func TestBuildRequestPayloadIncludesSentinelTokenIDAndFlow(t *testing.T) {
	payload := BuildRequestPayload(" did ", " authorize_continue ", "Mozilla/5.0")
	if payload["id"] != "did" {
		t.Fatalf("id = %v", payload["id"])
	}
	if payload["flow"] != "authorize_continue" {
		t.Fatalf("flow = %v", payload["flow"])
	}
	p, ok := payload["p"].(string)
	if !ok || !strings.HasPrefix(p, "gAAAAAC") {
		t.Fatalf("p = %v", payload["p"])
	}
}

func TestBuildNoAuthRequestPayloadIncludesEmptyPAndTrimsIDAndFlow(t *testing.T) {
	payload := BuildNoAuthRequestPayload(" did ", " authorize_continue ")
	if payload["p"] != "" {
		t.Fatalf("p = %v", payload["p"])
	}
	if payload["id"] != "did" {
		t.Fatalf("id = %v", payload["id"])
	}
	if payload["flow"] != "authorize_continue" {
		t.Fatalf("flow = %v", payload["flow"])
	}
}

func TestGenerateRequirementsTokenUsesImageCompatiblePrefix(t *testing.T) {
	token := GenerateRequirementsToken("")
	if !strings.HasPrefix(token, "gAAAAAC") {
		t.Fatalf("requirements token prefix = %q, want gAAAAAC", token[:min(len(token), 7)])
	}
	encoded := strings.TrimPrefix(token, "gAAAAAC")
	if _, err := base64.StdEncoding.DecodeString(encoded); err != nil {
		t.Fatalf("requirements token payload is not base64: %v", err)
	}
}

func TestGenerateTokensAtUseLocationAndInstant(t *testing.T) {
	for _, tc := range []struct {
		name, zone, date, want string
	}{
		{"Shanghai", "Asia/Shanghai", "2026-01-15T20:04:05.123Z", "Fri Jan 16 2026 04:04:05 GMT+0800"},
		{"NewYorkWinter", "America/New_York", "2026-01-15T20:04:05.123Z", "Thu Jan 15 2026 15:04:05 GMT-0500"},
		{"NewYorkSummer", "America/New_York", "2026-07-15T20:04:05.123Z", "Wed Jul 15 2026 16:04:05 GMT-0400"},
		{"Kathmandu", "Asia/Kathmandu", "2026-01-15T20:04:05.123Z", "Fri Jan 16 2026 01:49:05 GMT+0545"},
		{"NilLocation", "", "2026-01-15T20:04:05.123Z", "Thu Jan 15 2026 20:04:05 GMT+0000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now, err := time.Parse(time.RFC3339Nano, tc.date)
			if err != nil {
				t.Fatal(err)
			}
			var location *time.Location
			if tc.zone != "" {
				location, err = time.LoadLocation(tc.zone)
				if err != nil {
					t.Fatal(err)
				}
			}
			const userAgent = "Mozilla/5.0 TimezoneTest"
			requirements, _ := decodeTokenPayload(t, GenerateRequirementsTokenAt(userAgent, now, location), "gAAAAAC")
			proof, _ := decodeProofPayload(t, GenerateProofTokenAt(true, "seed", "ff", userAgent, now, location))
			for _, payload := range [][]any{requirements, proof} {
				assertPayloadIndex(t, payload, 1, tc.want)
				assertPayloadIndex(t, payload, 4, userAgent)
			}
			assertPayloadIndex(t, requirements, 13, float64(now.UnixMilli())/1000)
			assertPayloadIndex(t, requirements, 17, float64(now.Unix()))
			assertPayloadIndex(t, proof, 6, chatGPTImageMarker)
		})
	}
}

func TestGenerateLegacyTokensUseUTCRFC1123(t *testing.T) {
	for name, generate := range map[string]func() string{
		"requirements": func() string { return GenerateRequirementsToken("") },
		"imageProof":   func() string { return GenerateProofToken(true, "seed", "ff", "") },
		"webProof":     func() string { return GenerateChatGPTWebProofToken(true, "seed", "ff", "") },
	} {
		t.Run(name, func(t *testing.T) {
			before := time.Now().UTC().Truncate(time.Second)
			token := generate()
			prefix := "gAAAAAB"
			if name == "requirements" {
				prefix = "gAAAAAC"
			}
			payload, _ := decodeTokenPayload(t, token, prefix)
			date, ok := payload[1].(string)
			if !ok || !strings.HasSuffix(date, " UTC") {
				t.Fatalf("legacy date = %v, want UTC RFC1123", payload[1])
			}
			parsed, err := time.Parse(time.RFC1123, date)
			if err != nil || parsed.Before(before) || parsed.After(time.Now().UTC()) {
				t.Fatalf("legacy date = %q, parse error = %v", date, err)
			}
		})
	}
}

func TestGenerateProofTokenAtInputHandling(t *testing.T) {
	now := time.Date(2026, time.January, 15, 20, 4, 5, 0, time.UTC)
	for _, tc := range []struct {
		required         bool
		seed, difficulty string
	}{
		{false, "seed", "ff"},
		{true, " ", "ff"},
		{true, "seed", " "},
	} {
		if got := GenerateProofTokenAt(tc.required, tc.seed, tc.difficulty, "", now, nil); got != "" {
			t.Fatalf("token = %q, want empty", got)
		}
	}
	if got := GenerateProofTokenAt(true, " seed ", strings.Repeat("0", 129), "", now, nil); got != proofTokenFallback("seed") {
		t.Fatalf("fallback = %q", got)
	}
}

func TestGenerateProofTokenUsesImageCompatiblePrefix(t *testing.T) {
	token := GenerateProofToken(true, "seed", "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff", "")
	if !strings.HasPrefix(token, "gAAAAAB") {
		t.Fatalf("proof token prefix = %q, want gAAAAAB", token[:min(len(token), 7)])
	}
	encoded := strings.TrimPrefix(token, "gAAAAAB")
	if _, err := base64.StdEncoding.DecodeString(encoded); err != nil {
		t.Fatalf("proof token payload is not base64: %v", err)
	}
}

func TestGenerateProofTokenFallbackUsesTrimmedSpacedSeed(t *testing.T) {
	const seed = " seed "
	token := GenerateProofToken(true, seed, strings.Repeat("0", 129), "Mozilla/5.0 Test")
	if !strings.HasPrefix(token, proofTokenPrefix) {
		t.Fatalf("proof token prefix = %q, want %s", token[:min(len(token), len(proofTokenPrefix))], proofTokenPrefix)
	}

	originalFallbackSeed := base64.StdEncoding.EncodeToString([]byte(`"` + seed + `"`))
	trimmedFallbackSeed := base64.StdEncoding.EncodeToString([]byte(`"` + strings.TrimSpace(seed) + `"`))
	if !strings.Contains(token, trimmedFallbackSeed) {
		t.Fatalf("fallback token does not contain trimmed encoded seed %q; token=%q", trimmedFallbackSeed, token)
	}
	if strings.Contains(token, originalFallbackSeed) {
		t.Fatalf("fallback token contains original encoded seed %q; token=%q", originalFallbackSeed, token)
	}
}

func TestSolveProofTokenDoesNotMutatePayload(t *testing.T) {
	payload := buildProofPayload("seed", "Mozilla/5.0 Test", chatGPTImageMarker)
	payload[proofTokenNonceIndex] = 123

	if _, solved := solveProofToken("seed", "ff", payload); !solved {
		t.Fatal("solveProofToken did not solve easy proof")
	}
	if got := payload[proofTokenNonceIndex]; got != 123 {
		t.Fatalf("payload nonce = %v, want original 123", got)
	}
}

func TestGenerateChatGPTWebProofTokenReturnsEmptyWhenNotRequiredOrMissingInputs(t *testing.T) {
	cases := []struct {
		name       string
		required   bool
		seed       string
		difficulty string
	}{
		{name: "not required", required: false, seed: "seed", difficulty: "ff"},
		{name: "empty seed", required: true, seed: " ", difficulty: "ff"},
		{name: "empty difficulty", required: true, seed: "seed", difficulty: "\t"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if token := GenerateChatGPTWebProofToken(tc.required, tc.seed, tc.difficulty, "Mozilla/5.0 Test"); token != "" {
				t.Fatalf("token = %q, want empty", token)
			}
		})
	}
}

func TestGenerateChatGPTWebProofTokenBuildsChatGPTWebPayload(t *testing.T) {
	const userAgent = "Mozilla/5.0 ChatGPTWebTest"
	payload, raw := decodeProofPayload(t, GenerateChatGPTWebProofToken(true, "seed", "ff", userAgent))

	if strings.Contains(string(raw), "dpl=openai-images") {
		t.Fatalf("web proof payload should not contain images deployment marker: %s", raw)
	}
	if len(payload) != 13 {
		t.Fatalf("payload len = %d, want 13; payload=%v", len(payload), payload)
	}
	assertPayloadIndex(t, payload, 3, float64(0))
	assertPayloadIndex(t, payload, 4, userAgent)
	assertPayloadIndex(t, payload, 5, "https://chatgpt.com/")
	assertPayloadIndex(t, payload, 6, "")
	assertPayloadIndex(t, payload, 7, "en")
	assertPayloadIndex(t, payload, 8, "en-US")
	assertPayloadIndex(t, payload, 10, "plugins[object PluginArray]")
	assertPayloadIndex(t, payload, 11, "_reactListening")
	assertPayloadIndex(t, payload, 12, "alert")
}

func TestGenerateChatGPTWebProofTokenFallsBackWhenProofCannotBeSolved(t *testing.T) {
	const seed = "seed-for-web-fallback"
	token := GenerateChatGPTWebProofToken(true, seed, strings.Repeat("0", 129), "Mozilla/5.0 Test")
	if !strings.HasPrefix(token, "gAAAAAB") {
		t.Fatalf("proof token prefix = %q, want gAAAAAB", token[:min(len(token), 7)])
	}
	encoded := strings.TrimPrefix(token, "gAAAAAB")
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err == nil {
		var payload []any
		if json.Unmarshal(raw, &payload) == nil {
			t.Fatalf("fallback should not be a solved JSON payload: %v", payload)
		}
	}
	fallbackSeed := base64.StdEncoding.EncodeToString([]byte(`"` + seed + `"`))
	if !strings.Contains(token, fallbackSeed) {
		t.Fatalf("fallback token does not contain encoded seed fallback; token=%q", token)
	}
}

func decodeProofPayload(t *testing.T, token string) ([]any, []byte) {
	t.Helper()
	return decodeTokenPayload(t, token, "gAAAAAB")
}

func decodeTokenPayload(t *testing.T, token, prefix string) ([]any, []byte) {
	t.Helper()
	if !strings.HasPrefix(token, prefix) {
		t.Fatalf("token prefix = %q, want %s", token[:min(len(token), len(prefix))], prefix)
	}

	encoded := strings.TrimPrefix(token, prefix)
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("proof token payload is not base64: %v", err)
	}
	jsonPayload := raw
	if prefix == "gAAAAAC" {
		// Requirements retain the legacy challenge serializer's fragment boundaries.
		// Normalize those boundaries only for inspecting the encoded fields.
		text := strings.Replace(string(raw), ",null", ",null,", 1)
		jsonPayload = []byte(strings.Replace(text, "],", ",", 1))
	}
	var payload []any
	if err := json.Unmarshal(jsonPayload, &payload); err != nil {
		t.Fatalf("token payload is not json array: %v; raw=%s", err, raw)
	}
	return payload, raw
}

func assertPayloadIndex(t *testing.T, payload []any, index int, want any) {
	t.Helper()
	if len(payload) <= index || payload[index] != want {
		t.Fatalf("payload[%d] = %#v, want %#v; payload=%v", index, payloadAt(payload, index), want, payload)
	}
}

func payloadAt(payload []any, index int) any {
	if len(payload) <= index {
		return nil
	}
	return payload[index]
}

func TestResolveChatGPTWebTurnstileTokenSkipsWhenNotRequired(t *testing.T) {
	solver := &recordingTurnstileSolver{}
	token, err := ResolveChatGPTWebTurnstileToken(context.Background(), ChatGPTWebTurnstileChallenge{}, "Mozilla/5.0", solver)
	if err != nil {
		t.Fatalf("ResolveChatGPTWebTurnstileToken returned error: %v", err)
	}
	if token != "" {
		t.Fatalf("token = %q, want empty", token)
	}
	if solver.called {
		t.Fatal("solver should not be called when turnstile is not required")
	}
}

func TestResolveChatGPTWebTurnstileTokenReturnsPresetTokenWithoutSolver(t *testing.T) {
	solver := &recordingTurnstileSolver{}
	challenge := ChatGPTWebTurnstileChallenge{Required: true, Token: "  preset-token  "}
	token, err := ResolveChatGPTWebTurnstileToken(context.Background(), challenge, "Mozilla/5.0", solver)
	if err != nil {
		t.Fatalf("ResolveChatGPTWebTurnstileToken returned error: %v", err)
	}
	if token != "preset-token" {
		t.Fatalf("token = %q, want preset-token", token)
	}
	if solver.called {
		t.Fatal("solver should not be called when token is already present")
	}
}

func TestResolveChatGPTWebTurnstileTokenRejectsMissingChallengeData(t *testing.T) {
	_, err := ResolveChatGPTWebTurnstileToken(context.Background(), ChatGPTWebTurnstileChallenge{Required: true}, "Mozilla/5.0", nil)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "turnstile") {
		t.Fatalf("error %q does not mention turnstile", err)
	}
}

func TestResolveChatGPTWebTurnstileTokenRejectsNilSolver(t *testing.T) {
	_, err := ResolveChatGPTWebTurnstileToken(context.Background(), ChatGPTWebTurnstileChallenge{Required: true, DX: "  challenge-dx  "}, "Mozilla/5.0", nil)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "turnstile") {
		t.Fatalf("error %q does not mention turnstile", err)
	}
}

func TestResolveChatGPTWebTurnstileTokenInvokesSolverWithTrimmedInputs(t *testing.T) {
	solver := &recordingTurnstileSolver{token: "  solved-token  "}
	challenge := ChatGPTWebTurnstileChallenge{Required: true, DX: "  challenge-dx  ", SiteKey: "  site-key  ", Action: "  login  ", CData: "  cdata  "}
	token, err := ResolveChatGPTWebTurnstileToken(context.Background(), challenge, "  Mozilla/5.0 Test  ", solver)
	if err != nil {
		t.Fatalf("ResolveChatGPTWebTurnstileToken returned error: %v", err)
	}
	if token != "solved-token" {
		t.Fatalf("token = %q, want solved-token", token)
	}
	if !solver.called {
		t.Fatal("solver was not called")
	}
	if got := solver.challenge.ChallengeData(); got != "challenge-dx" {
		t.Fatalf("solver challenge data = %q, want challenge-dx", got)
	}
	if solver.challenge.SiteKey != "site-key" {
		t.Fatalf("solver site key = %q, want site-key", solver.challenge.SiteKey)
	}
	if solver.challenge.Action != "login" {
		t.Fatalf("solver action = %q, want login", solver.challenge.Action)
	}
	if solver.challenge.CData != "cdata" {
		t.Fatalf("solver cdata = %q, want cdata", solver.challenge.CData)
	}
	if solver.userAgent != "Mozilla/5.0 Test" {
		t.Fatalf("solver user agent = %q, want trimmed user agent", solver.userAgent)
	}
}

func TestResolveChatGPTWebTurnstileTokenRejectsEmptySolverToken(t *testing.T) {
	solver := &recordingTurnstileSolver{token: "   "}
	_, err := ResolveChatGPTWebTurnstileToken(context.Background(), ChatGPTWebTurnstileChallenge{Required: true, DX: "challenge-dx"}, "Mozilla/5.0", solver)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "turnstile") {
		t.Fatalf("error %q does not mention turnstile", err)
	}
}

func TestChatGPTWebTurnstileChallengeJSONUnmarshalSupportsAliases(t *testing.T) {
	var challenge ChatGPTWebTurnstileChallenge
	if err := json.Unmarshal([]byte(`{"required":true,"dx":"  dx-value  ","site_key":"site-key","action":"solve","cdata":"cdata"}`), &challenge); err != nil {
		t.Fatalf("unmarshal dx payload: %v", err)
	}
	if !challenge.Required {
		t.Fatal("required = false, want true")
	}
	if challenge.ChallengeData() != "dx-value" {
		t.Fatalf("challenge data = %q, want dx-value", challenge.ChallengeData())
	}
	if challenge.SiteKey != "site-key" {
		t.Fatalf("site key = %q, want site-key", challenge.SiteKey)
	}
	if challenge.Action != "solve" {
		t.Fatalf("action = %q, want solve", challenge.Action)
	}
	if challenge.CData != "cdata" {
		t.Fatalf("cdata = %q, want cdata", challenge.CData)
	}

	challenge = ChatGPTWebTurnstileChallenge{}
	if err := json.Unmarshal([]byte(`{"required":true,"bytecode":"  bytecode-value  ","sitekey":"site-key-2"}`), &challenge); err != nil {
		t.Fatalf("unmarshal bytecode payload: %v", err)
	}
	if challenge.ChallengeData() != "bytecode-value" {
		t.Fatalf("challenge data = %q, want bytecode-value", challenge.ChallengeData())
	}
	if challenge.SiteKey != "site-key-2" {
		t.Fatalf("site key = %q, want site-key-2", challenge.SiteKey)
	}
}

type recordingTurnstileSolver struct {
	called    bool
	challenge ChatGPTWebTurnstileChallenge
	userAgent string
	token     string
}

func (r *recordingTurnstileSolver) SolveChatGPTWebTurnstile(_ context.Context, challenge ChatGPTWebTurnstileChallenge, userAgent string) (string, error) {
	r.called = true
	r.challenge = challenge
	r.userAgent = userAgent
	if r.token == "" {
		return "", nil
	}
	return r.token, nil
}
