package service

import (
	"net/http"
	"testing"
)

func TestOpenAIImageUploadHeadersBrowserStyleAndNoSensitiveLeak(t *testing.T) {
	backendHeaders := http.Header{
		"User-Agent":            []string{"custom-agent"},
		"Accept-Language":       []string{"fr-FR"},
		"Authorization":         []string{"Bearer secret"},
		"Cookie":                []string{"oai-did=secret"},
		"Oai-Device-Id":         []string{"device"},
		"Openai-Sentinel-Token": []string{"sentinel"},
		"X-Openai-Target-Path":  []string{"/backend-api/files"},
		"Chatgpt-Account-Id":    []string{"account"},
	}
	headers := buildOpenAIImageBlobUploadHeaders("https://storage.example.net/container/blob", "image/png", backendHeaders)
	want := map[string]string{
		"Accept":          "*/*",
		"Accept-Language": "fr-FR",
		"Content-Type":    "image/png",
		"Origin":          "https://chatgpt.com",
		"Referer":         "https://chatgpt.com/",
		"User-Agent":      "custom-agent",
		"x-ms-blob-type":  "BlockBlob",
		"x-ms-version":    "2020-04-08",
		"Sec-Fetch-Dest":  "empty",
		"Sec-Fetch-Mode":  "cors",
		"Sec-Fetch-Site":  "cross-site",
	}
	for key, wantValue := range want {
		if headers[key] != wantValue {
			t.Fatalf("%s = %q, want %q; headers=%#v", key, headers[key], wantValue, headers)
		}
	}
	for _, key := range []string{"Authorization", "Cookie", "Oai-Device-Id", "Openai-Sentinel-Token", "X-Openai-Target-Path", "Chatgpt-Account-Id"} {
		if _, ok := headers[key]; ok {
			t.Fatalf("sensitive header %s leaked: %#v", key, headers)
		}
	}
}

func TestOpenAIImageUploadHeadersSecFetchSite(t *testing.T) {
	cases := map[string]string{
		"https://chatgpt.com/blob":         "same-origin",
		"https://chatgpt.com:443/blob":     "same-origin",
		"https://chatgpt.com:8443/blob":    "same-site",
		"https://files.chatgpt.com/blob":   "same-site",
		"http://files.chatgpt.com/blob":    "cross-site",
		"https://api.openai.com/blob":      "cross-site",
		"https://uploads.example.com/blob": "cross-site",
		"%":                                "cross-site",
	}
	for rawURL, want := range cases {
		if got := openAIImageBlobUploadSecFetchSite(rawURL); got != want {
			t.Fatalf("Sec-Fetch-Site for %q = %q, want %q", rawURL, got, want)
		}
	}
}
