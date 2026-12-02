package openai

import (
	"encoding/json"
	"strings"
	"testing"
)

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func TestDefaultInstructionsIdentity(t *testing.T) {
	if got := firstLine(DefaultInstructions); !strings.HasPrefix(got, "You are Codex, based on GPT-6.1.") {
		t.Errorf("default instructions: got first line %q, want GPT-6.1 identity", got)
	}
}

// CodexBaseInstructionsForModel 应按模型返回对应的真实 Codex base prompt。
func TestCodexBaseInstructionsForModel(t *testing.T) {
	cases := []struct {
		model    string
		wantHead string
	}{
		{"gpt-6.2-sol", "You are Codex, an agent based on GPT-6"},
		{"gpt-6.2-astra", "You are Codex, an agent based on GPT-6"},
		{"gpt-6.1-sol", "You are Codex, an agent based on GPT-6"},
		{"gpt-6.1-terra", "You are Codex, an agent based on GPT-6"},
		{"gpt-6-sol", "You are Codex, an agent based on GPT-6"},
		{"gpt-6-luna", "You are Codex, an agent based on GPT-6"},
		{"gpt-6-astra", "You are Codex, an agent based on GPT-6"},
		{"gpt-6", "You are Codex, an agent based on GPT-6"},
		{"openai/gpt-6-astra", "You are Codex, an agent based on GPT-6"},
		{"OPENAI/GPT-6_ASTRA", "You are Codex, an agent based on GPT-6"},
		{"gpt-6-astra-2026-09-01", "You are Codex, an agent based on GPT-6"},
		{"gpt-5.6", "You are Codex, an agent based on GPT-5"},
		{"gpt-5.6-sol", "You are Codex, an agent based on GPT-5"},
		{"gpt-5.6-terra", "You are Codex, an agent based on GPT-5"},
		{"gpt-5.6-luna", "You are Codex, an agent based on GPT-5"},
		{"gpt-5-codex", "You are Codex, based on GPT-5"},
		{"gpt-5.3-codex", "You are Codex, based on GPT-5"},
		{"gpt-5.3-codex-spark", "You are Codex, based on GPT-5"},
		{"gpt-5.1-codex-max", "You are Codex, based on GPT-5"},
		{"gpt-5.2-codex", "You are Codex, based on GPT-5"},
		{"openai/gpt-5.3-codex", "You are Codex, based on GPT-5"},
		{" OPENAI/GPT_5.3_CODEX_SPARK ", "You are Codex, based on GPT-5"},
		{"codex-max", "You are Codex, based on GPT-5"},
		{"codex-auto-review", "You are Codex, based on GPT-5"},
		{"gpt-5.5", "You are Codex, a coding agent based on GPT-5"},
		{" GPT-5.5 ", "You are Codex, a coding agent based on GPT-5"},
		{"gpt-5.2", "You are GPT-5.2 running in the Codex CLI"},
		{"gpt-5.1", "You are GPT-5.1 running in the Codex CLI"},
		{"gpt-5", "You are Codex, a coding agent based on GPT-5"},   // 回退到最新（GPT-5.5）
		{"gpt-5.4", "You are Codex, a coding agent based on GPT-5"}, // 未单独维护 → 最新
		{"gpt-5.3", "You are Codex, a coding agent based on GPT-5"}, // 未单独维护 → 最新
		{"some-unknown-model", "You are Codex, a coding agent based on GPT-5"},
		{"", "You are Codex, a coding agent based on GPT-5"}, // 回退到最新
	}
	for _, c := range cases {
		got := strings.TrimSpace(CodexBaseInstructionsForModel(c.model))
		if got == "" {
			t.Errorf("model %q: got empty instructions", c.model)
			continue
		}
		if !strings.HasPrefix(got, c.wantHead) {
			t.Errorf("model %q: got prefix %q, want %q", c.model, firstLine(got), c.wantHead)
		}
	}
}

func TestCodexBaseInstructionsForModelGPT61Sol(t *testing.T) {
	var metadata struct {
		ModelMessages struct {
			InstructionsTemplate string `json:"instructions_template"`
		} `json:"model_messages"`
	}
	if err := json.Unmarshal(CodexGPT61SolMetadata, &metadata); err != nil {
		t.Fatalf("decode GPT-6.1 Sol metadata: %v", err)
	}
	want := metadata.ModelMessages.InstructionsTemplate
	if strings.TrimSpace(want) == "" {
		t.Fatal("GPT-6.1 Sol instructions must be nonempty")
	}
	for _, model := range []string{
		"gpt-6.1-sol",
		"openai/gpt-6.1-sol-max",
		"GPT_6.1_SOL",
		"gpt-6.1-sol-openai-compact",
	} {
		t.Run(model, func(t *testing.T) {
			if got := CodexBaseInstructionsForModel(model); got != want {
				t.Error("expected the dedicated GPT-6.1 Sol instructions template")
			}
		})
	}
}
