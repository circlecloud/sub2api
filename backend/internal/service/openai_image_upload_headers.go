package service

import (
	"net/http"
	"net/url"
	"strings"
)

func buildOpenAIImageBlobUploadHeaders(uploadURL string, mimeType string, backendHeaders http.Header) map[string]string {
	fp := openAIWebFingerprintFromHeaders(backendHeaders)
	if mimeType = strings.TrimSpace(mimeType); mimeType == "" {
		mimeType = "application/octet-stream"
	}
	return map[string]string{
		"Accept":          "*/*",
		"Accept-Language": fp.AcceptLanguage,
		"Content-Type":    mimeType,
		"Origin":          "https://chatgpt.com",
		"Referer":         "https://chatgpt.com/",
		"User-Agent":      fp.UserAgent,
		"x-ms-blob-type":  "BlockBlob",
		"x-ms-version":    "2020-04-08",
		"Sec-Fetch-Dest":  "empty",
		"Sec-Fetch-Mode":  "cors",
		"Sec-Fetch-Site":  openAIImageBlobUploadSecFetchSite(uploadURL),
	}
}

func openAIImageBlobUploadSecFetchSite(uploadURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(uploadURL))
	if err != nil {
		return "cross-site"
	}
	if !strings.EqualFold(parsed.Scheme, "https") {
		return "cross-site"
	}
	host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
	port := strings.TrimSpace(parsed.Port())
	switch {
	case host == "chatgpt.com" && (port == "" || port == "443"):
		return "same-origin"
	case host == "chatgpt.com" || strings.HasSuffix(host, ".chatgpt.com"):
		return "same-site"
	default:
		return "cross-site"
	}
}
