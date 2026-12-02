package service


func TestIsIDEExtensionUpstreamEvent(t *testing.T) {
	for _, eventType := range []string{"queueEvent", "quotaBalanceEvent", " QUEUEEVENT "} {
		if !IsIDEExtensionUpstreamEvent(eventType) {
			t.Errorf("expected IDE extension event: %q", eventType)
		}
	}
	for _, eventType := range []string{"thread/started", "turn/completed", "item/completed", "response.created", "response.output_text.delta", "error", ""} {
		if IsIDEExtensionUpstreamEvent(eventType) {
			t.Errorf("unexpected IDE extension event: %q", eventType)
		}
	}
}
