package kiro

import "github.com/Wei-Shaw/sub2api/internal/domain"

type Model struct {
	ID      string `json:"id"`
	Object  string `json:"object,omitempty"`
	OwnedBy string `json:"owned_by,omitempty"`
}

func DefaultModels() []Model {
	return modelsFromIDs(domain.DefaultKiroPaidModelIDs)
}

func FreeModels() []Model {
	return modelsFromIDs(domain.DefaultKiroFreeModelIDs)
}

func modelsFromIDs(ids []string) []Model {
	models := make([]Model, 0, len(ids))
	for _, id := range ids {
		models = append(models, Model{
			ID:      id,
			Object:  "model",
			OwnedBy: "kiro",
		})
	}
	return models
}
