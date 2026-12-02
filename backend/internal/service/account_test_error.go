package service


// Admin account tests display the complete upstream body, including custom
// fields and whitespace. Credential redaction is applied at event serialization;
// persistent logs are sanitized separately.
func accountTestUpstreamDetail(body []byte) string {
	return string(body)
}

func accountTestHTTPError(prefix string, status int, body []byte) string {
	message := fmt.Sprintf("%s %d", prefix, status)
	if detail := accountTestUpstreamDetail(body); detail != "" {
		message += ": " + detail
	}
	return message
}
