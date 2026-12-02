package antigravityide

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func connectionTestPolicy(maxOutput int) *ConnectionTestPolicy {
	return &ConnectionTestPolicy{
		GenerationConfig:  &GeminiGenerationConfig{MaxOutputTokens: maxOutput, StopSequences: []string{"user:", "model:"}},
		SystemInstruction: &GeminiContent{Parts: []GeminiPart{{Text: "prepared identity"}}},
		ToolConfig:        &GeminiToolConfig{FunctionCallingConfig: &GeminiFunctionCallingConfig{Mode: "VALIDATED"}},
	}
}

func connectionTestCanonical(model string) CanonicalRequest {
	return CanonicalRequest{Protocol: ProtocolAnthropic, Model: model, MaxOutputTokens: 1024,
		System:   []CanonicalPart{{Kind: PartText, Text: "client system"}},
		Messages: []CanonicalMessage{{Role: "user", Parts: []CanonicalPart{{Kind: PartText, Text: "  literal (no content)  "}}}},
	}
}

func assertConnectionTestFields(t *testing.T, wire []byte, policy *ConnectionTestPolicy) {
	t.Helper()
	request := object(t, wire)["request"].(map[string]any)
	want := map[string]any{}
	for key, value := range map[string]any{"generationConfig": policy.GenerationConfig, "systemInstruction": policy.SystemInstruction, "toolConfig": policy.ToolConfig} {
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if string(encoded) != "null" {
			want[key] = object(t, []byte(`{"value":`+string(encoded)+`}`))["value"]
			if key == "systemInstruction" && policy.SystemInstruction.Role == "" {
				delete(want[key].(map[string]any), "role")
			}
		}
		if !reflect.DeepEqual(request[key], want[key]) {
			t.Errorf("%s = %#v, want %#v; wire %s", key, request[key], want[key], wire)
		}
	}
	if request["tools"] != nil {
		t.Errorf("test without declarations added tools: %s", wire)
	}
}

func TestConnectionTestPolicyTextConfiguration(t *testing.T) {
	for _, model := range []string{"gemini-3.1-flash-lite", "gemini-2.5-flash-thinking", "gemini-3.8-flash-high", "gemini-4-hydrogen-high", "claude-sonnet-5-5", "claude-sonnet-5-5-thinking", "claude-opus-5-5-high"} {
		for _, budget := range []int{256, 8192, 4096} {
			for _, native := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%d/native=%v", model, budget, native), func(t *testing.T) {
					policy := connectionTestPolicy(budget)
					before, _ := json.Marshal(policy)
					plan := NormalizePlan(fixedPlan())
					plan.Model = model
					var wire []byte
					var err error
					if native {
						wire, _, err = PrepareGeminiWithConnectionTestPolicy([]byte(`{"contents":[{"role":"user","parts":[{"text":"  literal (no content)  "}]}],"generationConfig":{"maxOutputTokens":1024,"thinkingConfig":{"thinkingBudget":128}},"systemInstruction":{"parts":[{"text":"client system"}]},"toolConfig":{"functionCallingConfig":{"mode":"NONE"}}}`), plan, policy)
					} else {
						wire, err = EncodeV1InternalRequestWithConnectionTestPolicy(connectionTestCanonical(model), plan, policy)
					}
					if err != nil {
						t.Fatal(err)
					}
					assertConnectionTestFields(t, wire, policy)
					if !bytes.Contains(wire, []byte(`"text":"  literal (no content)  "`)) {
						t.Fatalf("literal input lost: %s", wire)
					}
					after, _ := json.Marshal(policy)
					if !bytes.Equal(before, after) {
						t.Fatal("encoder mutated prepared policy")
					}
				})
			}
		}
	}
}

func TestConnectionTestPolicyExplicitThinking(t *testing.T) {
	for _, tc := range []struct {
		model      string
		thinking   *GeminiThinkingConfig
		descriptor *ModelDescriptor
	}{
		{"gemini-2.5-flash-thinking", &GeminiThinkingConfig{IncludeThoughts: true, ThinkingBudget: 128}, nil},
		{"gemini-3.8-flash-high", &GeminiThinkingConfig{IncludeThoughts: true, ThinkingLevel: "HIGH"}, nil},
		{"claude-fixture-thinking", &GeminiThinkingConfig{IncludeThoughts: true, ThinkingBudget: 128}, &ModelDescriptor{PhysicalModel: "claude-fixture-thinking", Family: "claude", ThinkingCapable: true, MaxOutputTokens: 4096}},
		{"claude-opus-5-5-high", &GeminiThinkingConfig{IncludeThoughts: true, ThinkingLevel: "HIGH"}, nil},
	} {
		t.Run(tc.model, func(t *testing.T) {
			policy := connectionTestPolicy(256)
			policy.GenerationConfig.ThinkingConfig = tc.thinking
			plan := NormalizePlan(fixedPlan())
			plan.Model = tc.model
			wire, err := EncodeV1InternalRequestWithConnectionTestPolicy(connectionTestCanonical(tc.model), plan, policy, tc.descriptor)
			if err != nil {
				t.Fatal(err)
			}
			assertConnectionTestFields(t, wire, policy)
			wire, _, err = PrepareGeminiWithConnectionTestPolicy([]byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`), plan, policy, tc.descriptor)
			if err != nil {
				t.Fatal(err)
			}
			assertConnectionTestFields(t, wire, policy)
		})
	}
}

func TestConnectionTestPolicyImageConfiguration(t *testing.T) {
	for _, size := range []string{"", "2K"} {
		t.Run("size="+size, func(t *testing.T) {
			model := "gemini-3.1-flash-image"
			policy := connectionTestPolicy(0)
			policy.GenerationConfig = &GeminiGenerationConfig{ImageConfig: &GeminiImageConfig{AspectRatio: "1:1", ImageSize: size}, ResponseModalities: []string{"TEXT", "IMAGE"}}
			if size != "" {
				policy.GenerationConfig.ImageConfig.AspectRatio = "16:9"
			}
			plan := NormalizePlan(V1InternalPlan{Project: "project", Model: model, RequestID: "image-test"})
			wire, err := EncodeV1InternalRequestWithConnectionTestPolicy(connectionTestCanonical(model), plan, policy)
			if err != nil {
				t.Fatal(err)
			}
			assertConnectionTestFields(t, wire, policy)
			envelope := object(t, wire)
			if envelope["requestType"] != "image_gen" || plan.EffectiveAction() != "generateContent" {
				t.Fatalf("image operation: %s", wire)
			}
			if size == "" && bytes.Contains(wire, []byte(`"imageSize"`)) {
				t.Fatalf("default imageSize added: %s", wire)
			}
			if bytes.Contains(wire, []byte(`"candidateCount"`)) {
				t.Fatalf("candidateCount added: %s", wire)
			}
			if _, _, err := PrepareGeminiWithConnectionTestPolicy([]byte(`{"contents":[{"parts":[{"text":"draw"}]}]}`), plan, policy); err == nil {
				t.Fatal("native Gemini accepted image model")
			}
		})
	}
}

func TestConnectionTestPolicyNilFieldsAreOmitted(t *testing.T) {
	policy := &ConnectionTestPolicy{GenerationConfig: &GeminiGenerationConfig{MaxOutputTokens: 256}}
	plan := NormalizePlan(fixedPlan())
	wire, err := EncodeV1InternalRequestWithConnectionTestPolicy(connectionTestCanonical(plan.Model), plan, policy)
	if err != nil {
		t.Fatal(err)
	}
	assertConnectionTestFields(t, wire, policy)
	wire, _, err = PrepareGeminiWithConnectionTestPolicy([]byte(`{"contents":[{"parts":[{"text":"hi"}]}],"systemInstruction":{"parts":[{"text":"client system"}]},"toolConfig":{"functionCallingConfig":{"mode":"NONE"}}}`), plan, policy)
	if err != nil {
		t.Fatal(err)
	}
	assertConnectionTestFields(t, wire, policy)
}

func TestConnectionTestPolicyRejectsIncompatibleConfiguration(t *testing.T) {
	for _, tc := range []struct {
		name, model, contains string
		configure             func(*ConnectionTestPolicy, *ModelDescriptor)
	}{
		{"missing-generation", "gemini-3.8-flash-high", "generationConfig", func(p *ConnectionTestPolicy, _ *ModelDescriptor) { p.GenerationConfig = nil }},
		{"negative-budget", "gemini-3.8-flash-high", "maxOutputTokens", func(p *ConnectionTestPolicy, _ *ModelDescriptor) { p.GenerationConfig.MaxOutputTokens = -1 }},
		{"hard-limit", "gemini-3.8-flash-high", "limit", func(_ *ConnectionTestPolicy, d *ModelDescriptor) { d.MaxOutputTokens = 128 }},
		{"invalid-descriptor-limit", "gemini-3.8-flash-high", "limit", func(_ *ConnectionTestPolicy, d *ModelDescriptor) { d.MaxOutputTokens = -1 }},
		{"family", "gemini-3.8-flash-high", "family", func(_ *ConnectionTestPolicy, d *ModelDescriptor) { d.Family = "claude" }},
		{"thinking-no-headroom", "gemini-2.5-flash-thinking", "thinking", func(p *ConnectionTestPolicy, _ *ModelDescriptor) {
			p.GenerationConfig.ThinkingConfig = &GeminiThinkingConfig{IncludeThoughts: true, ThinkingBudget: 256}
		}},
		{"thinking-unsupported", "gemini-3.1-flash-lite", "thinking", func(p *ConnectionTestPolicy, _ *ModelDescriptor) {
			p.GenerationConfig.ThinkingConfig = &GeminiThinkingConfig{IncludeThoughts: true, ThinkingBudget: 128}
		}},
		{"thinking-tier", "gemini-3.8-flash-high", "thinking", func(p *ConnectionTestPolicy, _ *ModelDescriptor) {
			p.GenerationConfig.ThinkingConfig = &GeminiThinkingConfig{IncludeThoughts: true, ThinkingLevel: "LOW"}
		}},
		{"bad-image", "gemini-3.1-flash-image", "aspect ratio", func(p *ConnectionTestPolicy, _ *ModelDescriptor) {
			p.GenerationConfig = &GeminiGenerationConfig{ImageConfig: &GeminiImageConfig{AspectRatio: "invalid"}}
		}},
		{"image-on-text", "gemini-3.8-flash-high", "image", func(p *ConnectionTestPolicy, _ *ModelDescriptor) {
			p.GenerationConfig.ImageConfig = &GeminiImageConfig{AspectRatio: "1:1"}
		}},
		{"sampling", "gemini-3.8-flash-high", "temperature", func(p *ConnectionTestPolicy, _ *ModelDescriptor) { temp := 3.0; p.GenerationConfig.Temperature = &temp }},
		{"bad-tool-mode", "gemini-3.8-flash-high", "mode", func(p *ConnectionTestPolicy, _ *ModelDescriptor) { p.ToolConfig.FunctionCallingConfig.Mode = "INVALID" }},
		{"system-media", "gemini-3.8-flash-high", "text", func(p *ConnectionTestPolicy, _ *ModelDescriptor) {
			p.SystemInstruction.Parts[0].InlineData = &GeminiInlineData{MimeType: "image/png", Data: "aGVsbG8="}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy := connectionTestPolicy(256)
			descriptor, _ := StaticModelDescriptor(tc.model)
			descriptor.PhysicalModel = tc.model
			tc.configure(policy, &descriptor)
			plan := NormalizePlan(V1InternalPlan{Project: "project", Model: tc.model})
			wire, err := EncodeV1InternalRequestWithConnectionTestPolicy(connectionTestCanonical(tc.model), plan, policy, &descriptor)
			if err == nil || !strings.Contains(err.Error(), tc.contains) {
				t.Fatalf("got wire=%s err=%v; want %q", wire, err, tc.contains)
			}
			if !IsImageModel(tc.model) {
				wire, _, err = PrepareGeminiWithConnectionTestPolicy([]byte(`{"contents":[{"parts":[{"text":"hi"}]}]}`), plan, policy, &descriptor)
				if err == nil || !strings.Contains(err.Error(), tc.contains) {
					t.Fatalf("native got wire=%s err=%v; want %q", wire, err, tc.contains)
				}
			}
		})
	}
}

func TestConnectionTestPolicyKeepsInputAndHistoryValidation(t *testing.T) {
	plan := NormalizePlan(fixedPlan())
	for _, body := range []string{
		`{"contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"image/png","data":"%%%"}}]}]}`,
		`{"contents":[{"role":"user","parts":[{"unknown":"hidden"}]}]}`,
		`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"maxOutputTokens":-1}}`,
	} {
		if _, _, err := PrepareGeminiWithConnectionTestPolicy([]byte(body), plan, connectionTestPolicy(256)); err == nil {
			t.Fatalf("invalid native request accepted: %s", body)
		}
	}
	request := connectionTestCanonical(plan.Model)
	request.MaxOutputTokens = -1
	if _, err := EncodeV1InternalRequestWithConnectionTestPolicy(request, plan, connectionTestPolicy(256)); err == nil {
		t.Fatal("invalid canonical input accepted")
	}
	request = connectionTestCanonical("claude-opus-5-5-high")
	request.Thinking = &CanonicalThinking{Type: "invalid"}
	claudePlan := NormalizePlan(V1InternalPlan{Project: "project", Model: request.Model})
	if _, err := EncodeV1InternalRequestWithConnectionTestPolicy(request, claudePlan, connectionTestPolicy(256)); err == nil {
		t.Fatal("invalid canonical thinking accepted")
	}
	request = connectionTestCanonical(plan.Model)
	request.Messages[0].Parts = []CanonicalPart{{Kind: PartImage, Image: &CanonicalImage{MediaType: "image/png", Data: "%%%"}}}
	if _, err := EncodeV1InternalRequestWithConnectionTestPolicy(request, plan, connectionTestPolicy(256)); err == nil {
		t.Fatal("invalid canonical image accepted")
	}
	for _, native := range []bool{false, true} {
		t.Run(fmt.Sprintf("history/native=%v", native), func(t *testing.T) {
			var wire []byte
			var err error
			if native {
				wire, _, err = PrepareGeminiWithConnectionTestPolicy(fixture(t, "gemini_history.json"), plan, connectionTestPolicy(256))
			} else {
				request, decodeErr := DecodeClientRequestAsForModel(ProtocolAnthropic, fixture(t, "messages_history.json"), plan.Model)
				if decodeErr != nil {
					t.Fatal(decodeErr)
				}
				wire, err = EncodeV1InternalRequestWithConnectionTestPolicy(request, plan, connectionTestPolicy(256))
			}
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Contains(wire, []byte(`"functionResponse"`)) || !bytes.Contains(wire, []byte(`"thoughtSignature":"EsgKCsUKQUJDRA=="`)) || !bytes.Contains(wire, []byte(`"thought":true`)) {
				t.Fatalf("signature history lost: %s", wire)
			}
		})
	}
}

func TestConnectionTestPolicyOrdinaryEntryPointsStayIsolated(t *testing.T) {
	for _, tc := range []struct {
		protocol ClientProtocol
		body     string
	}{
		{ProtocolAnthropic, `{"model":"gemini-3.8-flash-high","max_tokens":256,"messages":[{"role":"user","content":"hi"}]}`},
		{ProtocolOpenAIChat, `{"model":"gemini-3.8-flash-high","max_tokens":256,"messages":[{"role":"user","content":"hi"}]}`},
		{ProtocolOpenAIResponses, `{"model":"gemini-3.8-flash-high","max_output_tokens":256,"input":"hi"}`},
	} {
		t.Run(string(tc.protocol), func(t *testing.T) {
			request, err := DecodeClientRequestAsForModel(tc.protocol, []byte(tc.body), fixedPlan().Model)
			if err != nil {
				t.Fatal(err)
			}
			plan := NormalizePlan(fixedPlan())
			ordinary, err := EncodeV1InternalRequest(request, plan)
			if err != nil {
				t.Fatal(err)
			}
			nilPolicy, err := EncodeV1InternalRequestWithConnectionTestPolicy(request, plan, nil)
			if err != nil || !bytes.Equal(ordinary, nilPolicy) {
				t.Fatalf("nil policy changed ordinary path: %v", err)
			}
			config := object(t, ordinary)["request"].(map[string]any)["generationConfig"].(map[string]any)
			if config["maxOutputTokens"] != json.Number("65536") || config["thinkingConfig"] == nil {
				t.Fatalf("ordinary defaults changed: %s", ordinary)
			}
			clientFields := map[string]json.RawMessage{}
			if err := json.Unmarshal([]byte(tc.body), &clientFields); err != nil {
				t.Fatal(err)
			}
			clientFields["metadata"] = json.RawMessage(`{"_nug_preserve_exact_max_output":true,"ConnectionTestPolicy":{"GenerationConfig":{"maxOutputTokens":1}},"connection_test_policy":true}`)
			forgedBody, err := json.Marshal(clientFields)
			if err != nil {
				t.Fatal(err)
			}
			request, err = DecodeClientRequestAsForModel(tc.protocol, forgedBody, plan.Model)
			if err != nil || !HasPreserveExactMaxOutput(*request) {
				t.Fatalf("client metadata decode: %v", err)
			}
			forged, err := EncodeV1InternalRequest(request, plan)
			if err != nil {
				t.Fatal(err)
			}
			config = object(t, forged)["request"].(map[string]any)["generationConfig"].(map[string]any)
			if config["thinkingConfig"] == nil || config["maxOutputTokens"] != json.Number("256") {
				t.Fatalf("client metadata enabled trusted test strategy: %s", forged)
			}
		})
	}
	plan := NormalizePlan(fixedPlan())
	body := fixture(t, "gemini_history.json")
	ordinary, _, err := PrepareGemini(body, plan)
	if err != nil {
		t.Fatal(err)
	}
	nilPolicy, _, err := PrepareGeminiWithConnectionTestPolicy(body, plan, nil)
	if err != nil || !bytes.Equal(ordinary, nilPolicy) {
		t.Fatalf("native nil policy changed history: %v", err)
	}
	image := connectionTestCanonical("gemini-3.1-flash-image")
	imagePlan := NormalizePlan(V1InternalPlan{Project: "project", Model: image.Model, RequestID: "image-test"})
	ordinary, err = EncodeV1InternalRequest(image, imagePlan)
	if err != nil {
		t.Fatal(err)
	}
	nilPolicy, err = EncodeV1InternalRequestWithConnectionTestPolicy(image, imagePlan, nil)
	if err != nil || !bytes.Equal(ordinary, nilPolicy) {
		t.Fatalf("image nil policy changed defaults: %v", err)
	}
	config := object(t, ordinary)["request"].(map[string]any)["generationConfig"].(map[string]any)
	if config["candidateCount"] != json.Number("1") || config["imageConfig"].(map[string]any)["imageSize"] != "4K" {
		t.Fatalf("ordinary image defaults changed: %s", ordinary)
	}
}

func TestConnectionTestPolicyRetainsPreparedGenerationFields(t *testing.T) {
	for _, image := range []bool{false, true} {
		t.Run(fmt.Sprintf("image=%v", image), func(t *testing.T) {
			temp, topP, topK := 0.7, 0.9, 8
			policy := connectionTestPolicy(512)
			policy.SystemInstruction.Role = "user"
			policy.SystemInstruction.Parts = append(policy.SystemInstruction.Parts, GeminiPart{Text: "second prepared part"})
			policy.GenerationConfig.Temperature = &temp
			policy.GenerationConfig.TopP = &topP
			policy.GenerationConfig.TopK = &topK
			model := "gemini-3.1-flash-lite"
			if image {
				model = "gemini-3-pro-image"
				policy.GenerationConfig.ImageConfig = &GeminiImageConfig{AspectRatio: "16:9", ImageSize: "2K"}
				policy.GenerationConfig.CandidateCount = 1
				policy.GenerationConfig.ResponseModalities = []string{"TEXT", "IMAGE"}
			}
			plan := NormalizePlan(V1InternalPlan{Project: "project", Model: model})
			wire, err := EncodeV1InternalRequestWithConnectionTestPolicy(connectionTestCanonical(model), plan, policy)
			if err != nil {
				t.Fatal(err)
			}
			assertConnectionTestFields(t, wire, policy)
			if !image {
				wire, _, err = PrepareGeminiWithConnectionTestPolicy([]byte(`{"contents":[{"parts":[{"text":"hi"}]}]}`), plan, policy)
				if err != nil {
					t.Fatal(err)
				}
				assertConnectionTestFields(t, wire, policy)
			}
		})
	}
}

func TestConnectionTestPolicyClientMetadataDoesNotSelectNativeStrategy(t *testing.T) {
	body := []byte(`{"contents":[{"parts":[{"text":"hi"}]}],"generationConfig":{"maxOutputTokens":256},"metadata":{"_nug_preserve_exact_max_output":true,"connection_test_policy":true,"ConnectionTestPolicy":{"GenerationConfig":{"maxOutputTokens":1}}},"connection_test_policy":{"generationConfig":{"maxOutputTokens":1}},"ConnectionTestPolicy":{"GenerationConfig":{"maxOutputTokens":1}}}`)
	wire, _, err := PrepareGemini(body, NormalizePlan(fixedPlan()))
	if err != nil {
		t.Fatal(err)
	}
	request := object(t, wire)["request"].(map[string]any)
	config := request["generationConfig"].(map[string]any)
	if config["maxOutputTokens"] != json.Number("65536") || config["thinkingConfig"] == nil || request["toolConfig"].(map[string]any)["functionCallingConfig"].(map[string]any)["mode"] != "NONE" {
		t.Fatalf("client body selected trusted native strategy: %s", wire)
	}
}

func TestConnectionTestPolicyOrdinaryThinkingBudgets(t *testing.T) {
	for _, tc := range []struct {
		model      string
		descriptor *ModelDescriptor
		wantMax    int
	}{
		{"claude-opus-5-5-high", nil, 128000},
		{"gemini-fixture-thinking", &ModelDescriptor{PhysicalModel: "gemini-fixture-thinking", Family: "gemini", ThinkingCapable: true, ThinkingBudget: 128, MaxOutputTokens: 10000}, 8320},
		{"gemini-fixture-dynamic", &ModelDescriptor{PhysicalModel: "gemini-fixture-dynamic", Family: "gemini", ThinkingCapable: true, ThinkingBudget: -1, MaxOutputTokens: 10000}, 10000},
	} {
		t.Run(tc.model, func(t *testing.T) {
			request := connectionTestCanonical(tc.model)
			request.MaxOutputTokens = 256
			plan := NormalizePlan(V1InternalPlan{Project: "project", Model: tc.model})
			wire, err := EncodeV1InternalRequest(request, plan, tc.descriptor)
			if err != nil {
				t.Fatal(err)
			}
			nilPolicy, err := EncodeV1InternalRequestWithConnectionTestPolicy(request, plan, nil, tc.descriptor)
			if err != nil || !bytes.Equal(wire, nilPolicy) {
				t.Fatalf("nil policy changed ordinary thinking: %v", err)
			}
			config := object(t, wire)["request"].(map[string]any)["generationConfig"].(map[string]any)
			if config["maxOutputTokens"] != json.Number(fmt.Sprint(tc.wantMax)) || config["thinkingConfig"] == nil {
				t.Fatalf("ordinary thinking changed: %s", wire)
			}
			policy := connectionTestPolicy(256)
			wire, err = EncodeV1InternalRequestWithConnectionTestPolicy(request, plan, policy, tc.descriptor)
			if err != nil {
				t.Fatal(err)
			}
			assertConnectionTestFields(t, wire, policy)
		})
	}
}

func TestConnectionTestPolicyModelIntentBoundary(t *testing.T) {
	policy := connectionTestPolicy(256)
	for _, intent := range []RequestIntent{IntentImageGen, IntentCheckpoint, IntentWebSearch} {
		t.Run(string(intent), func(t *testing.T) {
			plan := NormalizePlan(V1InternalPlan{Project: "project", Model: "gemini-3.8-flash-high", Intent: intent})
			if _, err := EncodeV1InternalRequestWithConnectionTestPolicy(connectionTestCanonical(plan.Model), plan, policy); err == nil {
				t.Fatalf("unsupported model/intent accepted: %+v", plan)
			}
		})
	}
	request := connectionTestCanonical("")
	if _, err := EncodeV1InternalRequestWithConnectionTestPolicy(request, V1InternalPlan{}, policy); err == nil {
		t.Fatal("empty model accepted")
	}
}
