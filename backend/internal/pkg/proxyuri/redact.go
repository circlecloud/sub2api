package proxyuri

import (
	"net/url"
	"sort"
	"strings"
)

var sensitiveQueryKeys = map[string]struct{}{
	"access_token": {},
	"apikey":       {},
	"api_key":      {},
	"auth":         {},
	"key":          {},
	"password":     {},
	"passwd":       {},
	"pwd":          {},
	"secret":       {},
	"token":        {},
}

func RedactProxyURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		return raw
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme == "ss" || scheme == "ss2022" {
		if redacted, ok := redactShadowsocksOpaqueURL(raw, u); ok {
			return redacted
		}
	}
	if u.User != nil {
		username := u.User.Username()
		_, hasPassword := u.User.Password()
		switch scheme {
		case "ss", "ss2022":
			u.User = url.UserPassword("***", "***")
		case "trojan":
			u.User = url.User("***")
		default:
			if hasPassword {
				u.User = url.UserPassword(username, "***")
			} else if username != "" {
				u.User = url.User("***")
			}
		}
	}
	redactSensitiveQuery(u)
	return unescapeRedactionMarker(u.String())
}

func redactShadowsocksOpaqueURL(raw string, parsed *url.URL) (string, bool) {
	if parsed == nil || parsed.User != nil {
		return "", false
	}
	payload := parsed.Opaque
	if payload == "" {
		prefix := parsed.Scheme + "://"
		if !strings.HasPrefix(strings.ToLower(raw), strings.ToLower(prefix)) {
			return "", false
		}
		payload = raw[len(prefix):]
		if idx := strings.IndexAny(payload, "?#"); idx >= 0 {
			payload = payload[:idx]
		}
	}
	payload = strings.TrimPrefix(payload, "//")
	if payload == "" || strings.Contains(payload, "@") {
		return "", false
	}
	decoded, err := decodeBase64URLString(payload)
	if err != nil {
		return "", false
	}
	decodedURL, err := url.Parse("ss://" + decoded)
	if err == nil && decodedURL.User != nil && decodedURL.Host != "" {
		decodedURL.Scheme = parsed.Scheme
		decodedURL.User = url.UserPassword("***", "***")
		decodedURL.RawQuery = parsed.RawQuery
		decodedURL.Fragment = parsed.Fragment
		redactSensitiveQuery(decodedURL)
		return unescapeRedactionMarker(decodedURL.String()), true
	}
	redacted := &url.URL{Scheme: parsed.Scheme, RawQuery: parsed.RawQuery, Fragment: parsed.Fragment}
	if parsed.Opaque != "" {
		redacted.Opaque = "***"
	} else {
		redacted.Host = "***"
	}
	redactSensitiveQuery(redacted)
	return unescapeRedactionMarker(redacted.String()), true
}

func redactSensitiveQuery(u *url.URL) {
	if u == nil || u.RawQuery == "" {
		return
	}
	q := u.Query()
	keys := make([]string, 0, len(q))
	for key := range q {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	changed := false
	for _, key := range keys {
		if _, ok := sensitiveQueryKeys[strings.ToLower(key)]; ok {
			q.Set(key, "***")
			changed = true
		}
	}
	if changed {
		u.RawQuery = q.Encode()
	}
}

func unescapeRedactionMarker(value string) string {
	return strings.ReplaceAll(value, "%2A%2A%2A", "***")
}
