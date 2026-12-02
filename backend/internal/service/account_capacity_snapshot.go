package service

// AccountCapacitySnapshot contains only live capacity/runtime state used by the
// admin account capacity column. It deliberately excludes usage, budget, quota,
// and historical account fields.
type AccountCapacitySnapshot struct {
	CurrentConcurrency  int                         `json:"current_concurrency"`
	ProxyPoolAssignment *ProxyPoolAssignmentSummary `json:"proxy_pool_assignment,omitempty"`
	ActiveSessions      *int                        `json:"active_sessions,omitempty"`
	CurrentRPM          *int                        `json:"current_rpm,omitempty"`
}
