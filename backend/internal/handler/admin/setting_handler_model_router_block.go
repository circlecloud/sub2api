package admin

import (
	"encoding/json"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// A value wrapper distinguishes an omitted update from explicit JSON null.
type openAIModelRouterBlockUpdate struct {
	Config *service.OpenAIModelRouterBlockConfig
}

func (u *openAIModelRouterBlockUpdate) UnmarshalJSON(data []byte) error {
	var config service.OpenAIModelRouterBlockConfig
	if err := json.Unmarshal(data, &config); err != nil {
		return err
	}
	u.Config = &config
	return nil
}
