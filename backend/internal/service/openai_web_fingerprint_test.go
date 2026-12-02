package service

import (
	"net/http"
	"testing"
)

func TestOpenAIWebFingerprintDefaultsMatchCurrentImageBackend(t *testing.T) {
	fp := DefaultOpenAIWebFingerprint()
	if fp.UserAgent != openAIImageBackendUserAgent {
		t.Fatalf("UserAgent = %q", fp.UserAgent)
	}
	if fp.SecCHUA != openAIImageBackendSecCHUA || fp.SecCHUAFullVersionList != openAIImageBackendSecCHUAFullList {
		t.Fatalf("sec-ch-ua defaults do not match image backend constants")
	}
	if fp.AcceptLanguage != openAIImageBackendAcceptLanguage || fp.OAILanguage != openAIImageBackendLanguage {
		t.Fatalf("language defaults do not match image backend constants")
	}
	if fp.OAIClientVersion != openAIImageBackendClientVersion || fp.OAIClientBuildNumber != openAIImageBackendClientBuildNumber {
		t.Fatalf("client metadata defaults do not match image backend constants")
	}
	if fp.PageWidth != 1440 || fp.PageHeight != 900 || fp.ScreenWidth != 1920 || fp.ScreenHeight != 1080 || fp.PixelRatio != 1 || fp.TimeSinceLoadedMS != 200 {
		t.Fatalf("context defaults = %#v", fp)
	}
}

func TestOpenAIWebFingerprintHeadersDoNotSetSessionState(t *testing.T) {
	headers := http.Header{}
	applyOpenAIWebFingerprintHeaders(headers, DefaultOpenAIWebFingerprint())

	for _, key := range []string{
		"User-Agent",
		"Accept-Language",
		"Sec-Ch-Ua",
		"Sec-Ch-Ua-Arch",
		"Sec-Ch-Ua-Bitness",
		"Sec-Ch-Ua-Full-Version",
		"Sec-Ch-Ua-Full-Version-List",
		"Sec-Ch-Ua-Mobile",
		"Sec-Ch-Ua-Model",
		"Sec-Ch-Ua-Platform",
		"Sec-Ch-Ua-Platform-Version",
		"oai-language",
		"oai-client-version",
		"oai-client-build-number",
	} {
		if headers.Get(key) == "" {
			t.Fatalf("%s was not set", key)
		}
	}
	for _, key := range []string{"Cookie", "Authorization", "oai-device-id", "oai-session-id"} {
		if headers.Get(key) != "" {
			t.Fatalf("%s leaked into fingerprint headers", key)
		}
	}
}

func TestOpenAIWebFingerprintContextualInfoAndHeaderOverrides(t *testing.T) {
	info := openAIWebClientContextualInfo(DefaultOpenAIWebFingerprint())
	if info["app_name"] != "chatgpt.com" || info["page_width"] != 1440 || info["screen_height"] != 1080 {
		t.Fatalf("unexpected contextual info: %#v", info)
	}
	fp := openAIWebFingerprintFromHeaders(http.Header{
		"User-Agent":      []string{"custom-agent"},
		"Accept-Language": []string{"ja-JP"},
	})
	if fp.UserAgent != "custom-agent" || fp.AcceptLanguage != "ja-JP" {
		t.Fatalf("header overrides not applied: %#v", fp)
	}
	if fp.SecCHUA != openAIImageBackendSecCHUA {
		t.Fatalf("sec-ch defaults should be preserved")
	}
}
