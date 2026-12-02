package kiro

import (
	"encoding/json"
	"strings"
)

type AvailableModelsResponse struct {
	Models       []AvailableModel `json:"models"`
	NextToken    string           `json:"nextToken,omitempty"`
	NextTokenAlt string           `json:"next_token,omitempty"`
}

type AvailableModel struct {
	ModelID     string `json:"model_id,omitempty"`
	ModelIDAlt  string `json:"modelId,omitempty"`
	ID          string `json:"id,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	DisplayAlt  string `json:"displayName,omitempty"`
	Name        string `json:"name,omitempty"`
	Type        string `json:"type,omitempty"`
	CreatedAt   string `json:"created_at,omitempty"`
	CreatedAlt  string `json:"createdAt,omitempty"`
}

func (m AvailableModel) ResolvedID() string {
	return firstNonBlank(m.ModelID, m.ModelIDAlt, m.ID)
}

func (m AvailableModel) ResolvedDisplayName() string {
	return firstNonBlank(m.DisplayName, m.DisplayAlt, m.Name, m.ResolvedID())
}

func (m AvailableModel) ResolvedType() string {
	return firstNonBlank(m.Type, "model")
}

func (m AvailableModel) ResolvedCreatedAt() string {
	return firstNonBlank(m.CreatedAt, m.CreatedAlt)
}

func ParseAvailableModels(body []byte) (*AvailableModelsResponse, error) {
	var response AvailableModelsResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, err
	}
	if strings.TrimSpace(response.NextToken) == "" {
		response.NextToken = strings.TrimSpace(response.NextTokenAlt)
	} else {
		response.NextToken = strings.TrimSpace(response.NextToken)
	}
	response.NextTokenAlt = ""
	return &response, nil
}

func ModelsFromAvailableModels(models []AvailableModel) []Model {
	out := make([]Model, 0, len(models))
	for _, model := range models {
		id := model.ResolvedID()
		if id == "" {
			continue
		}
		out = append(out, Model{
			ID:      id,
			Object:  model.ResolvedType(),
			OwnedBy: "kiro",
		})
	}
	return out
}

func firstNonBlank(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
