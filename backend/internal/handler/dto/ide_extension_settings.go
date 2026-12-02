package dto

type IDEExtensionSettings struct {
	EventUserAgentKeywords []string `json:"event_user_agent_keywords"`
	BlockUpstreamEvents    bool     `json:"block_upstream_events"`
}
