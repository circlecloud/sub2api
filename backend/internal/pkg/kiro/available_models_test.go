package kiro

import "testing"

func TestParseAvailableModelsAcceptsModelIDVariants(t *testing.T) {
	resp, err := ParseAvailableModels([]byte(`{
		"models": [
			{"model_id":"claude-sonnet-4-6","display_name":"Claude Sonnet 4.6"},
			{"modelId":"claude-opus-4-6","displayName":"Claude Opus 4.6"},
			{"id":"claude-haiku-4-5","name":"Claude Haiku 4.5"}
		]
	}`))
	if err != nil {
		t.Fatalf("ParseAvailableModels returned error: %v", err)
	}

	models := ModelsFromAvailableModels(resp.Models)
	if len(models) != 3 {
		t.Fatalf("models length = %d, want 3: %+v", len(models), models)
	}
	wantIDs := []string{"claude-sonnet-4-6", "claude-opus-4-6", "claude-haiku-4-5"}
	for i, want := range wantIDs {
		if models[i].ID != want {
			t.Fatalf("models[%d].ID = %q, want %q", i, models[i].ID, want)
		}
		if models[i].Object != "model" || models[i].OwnedBy != "kiro" {
			t.Fatalf("models[%d] metadata = %+v, want kiro model", i, models[i])
		}
	}
}

func TestParseAvailableModelsPreservesNextToken(t *testing.T) {
	resp, err := ParseAvailableModels([]byte(`{"models":[],"nextToken":"page-2"}`))
	if err != nil {
		t.Fatalf("ParseAvailableModels returned error: %v", err)
	}
	if resp.NextToken != "page-2" {
		t.Fatalf("NextToken = %q, want page-2", resp.NextToken)
	}
}

func TestModelsFromAvailableModelsSkipsEmptyIDs(t *testing.T) {
	models := ModelsFromAvailableModels([]AvailableModel{
		{DisplayName: "missing id"},
		{ModelID: "claude-sonnet-4-6"},
	})
	if len(models) != 1 {
		t.Fatalf("models length = %d, want 1: %+v", len(models), models)
	}
	if models[0].ID != "claude-sonnet-4-6" {
		t.Fatalf("models[0].ID = %q", models[0].ID)
	}
}
