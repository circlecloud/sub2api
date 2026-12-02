package antigravityide

import (
	"encoding/json"
	"reflect"
	"sort"
	"testing"
)

func TestLiveDescriptorSupportsNewGeminiAcrossInputs(t *testing.T) {
	const model = "gemini-fixture-new-high"
	descriptor, ok := ModelDescriptorFromAvailableModel(model, json.RawMessage(`{"displayName":"New Gemini","supportsThinking":true,"thinkingLevel":"HIGH","maxOutputTokens":77777,"maxTokens":1048576,"modelEnum":"FIXTURE_NEW_MODEL"}`))
	if !ok || descriptor.PhysicalModel != model || descriptor.ContextWindow != 1048576 || descriptor.MaxOutputTokens != 77777 || descriptor.ThinkingLevel != "HIGH" {
		t.Fatalf("descriptor: %+v %v", descriptor, ok)
	}
	for _, native := range []bool{false, true} {
		t.Run(map[bool]string{false: "messages", true: "gemini"}[native], func(t *testing.T) {
			plan := fixedPlan()
			plan.Model = model
			var wire []byte
			var err error
			if native {
				wire, _, err = PrepareGemini([]byte(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`), plan, &descriptor)
			} else {
				wire, _, err = PrepareMessages([]byte(`{"model":"gemini-fixture-new-high","max_tokens":32768,"messages":[{"role":"user","content":"hello"}]}`), plan, &descriptor)
			}
			if err != nil {
				t.Fatal(err)
			}
			request := object(t, wire)["request"].(map[string]any)
			config := request["generationConfig"].(map[string]any)
			if config["maxOutputTokens"] != json.Number("77777") || config["thinkingConfig"].(map[string]any)["thinkingLevel"] != "HIGH" || request["labels"].(map[string]any)["model_enum"] != "FIXTURE_NEW_MODEL" {
				t.Fatalf("live capabilities omitted: %s", wire)
			}
		})
	}
}

func TestDescriptorFallbackDoesNotMutateSharedStaticCapabilities(t *testing.T) {
	body := []byte(`{"model":"gemini-3.8-flash-high","max_tokens":32768,"messages":[{"role":"user","content":"hello"}]}`)
	baseline, err := EncodeMessages(body, fixedPlan())
	if err != nil {
		t.Fatal(err)
	}
	mismatch := &ModelDescriptor{PhysicalModel: "different-model", ThinkingLevel: "LOW", MaxOutputTokens: 12345}
	for _, descriptor := range []*ModelDescriptor{nil, mismatch} {
		wire, err := EncodeMessages(body, fixedPlan(), descriptor)
		if err != nil {
			t.Fatal(err)
		}
		if string(wire) != string(baseline) {
			t.Fatalf("fallback changed: %s", wire)
		}
	}
	const model = "gemini-account-only-model"
	first := &ModelDescriptor{PhysicalModel: model, Family: "gemini", ThinkingCapable: true, ThinkingLevel: "HIGH", MaxOutputTokens: 81000}
	second := &ModelDescriptor{PhysicalModel: model, Family: "gemini", ThinkingCapable: true, ThinkingLevel: "LOW", MaxOutputTokens: 52000}
	plan := fixedPlan()
	plan.Model = model
	for _, descriptor := range []*ModelDescriptor{first, second, first} {
		wire, _, err := PrepareGemini([]byte(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`), plan, descriptor)
		if err != nil {
			t.Fatal(err)
		}
		config := object(t, wire)["request"].(map[string]any)["generationConfig"].(map[string]any)
		if config["thinkingConfig"].(map[string]any)["thinkingLevel"] != descriptor.ThinkingLevel {
			t.Fatalf("descriptor leaked across requests: %s", wire)
		}
	}
	if _, ok := StaticModelDescriptor(model); ok {
		t.Fatal("live model entered shared static registry")
	}
}

func TestModelDirectoryAndRegistryFieldSemantics(t *testing.T) {
	ids := ModelIDs()
	if !sort.StringsAreSorted(ids) || len(ids) == 0 {
		t.Fatal("directory not sorted")
	}
	original := append([]string(nil), ids...)
	ids[0] = "modified"
	if !reflect.DeepEqual(ModelIDs(), original) {
		t.Fatal("directory is not owned")
	}
	descriptor, ok := ModelDescriptorFromAvailableModel("gemini-fixture-new", json.RawMessage(`{"maxTokens":1000000,"maxOutputTokens":2000,"inputTokenLimit":1500000,"contextWindow":2000000,"supportsThinking":false}`))
	if !ok || descriptor.MaxOutputTokens != 2000 || descriptor.ContextWindow != 2000000 || descriptor.ThinkingCapable {
		t.Fatalf("registry semantics: %+v", descriptor)
	}
	for _, raw := range []json.RawMessage{json.RawMessage(`null`), json.RawMessage(`{"maxOutputTokens":"wrong"}`), json.RawMessage(`{"thinkingLevel":"UNRECOGNIZED"}`)} {
		if _, ok := ModelDescriptorFromAvailableModel("gemini-fixture-new", raw); ok {
			t.Fatalf("malformed registry accepted: %s", raw)
		}
	}
}
