package service

import (
	"net/http"
	"strings"
)

type OpenAIWebFingerprint struct {
	ProfileName            string
	UserAgent              string
	SecCHUA                string
	SecCHUAArch            string
	SecCHUABitness         string
	SecCHUAFullVersion     string
	SecCHUAFullVersionList string
	SecCHUAMobile          string
	SecCHUAModel           string
	SecCHUAPlatform        string
	SecCHUAPlatformVersion string
	AcceptLanguage         string
	OAILanguage            string
	OAIClientVersion       string
	OAIClientBuildNumber   string
	IsDarkMode             bool
	TimeSinceLoadedMS      int
	PageHeight             int
	PageWidth              int
	PixelRatio             float64
	ScreenHeight           int
	ScreenWidth            int
	Impersonate            string
}

func DefaultOpenAIWebFingerprint() OpenAIWebFingerprint {
	return OpenAIWebFingerprint{
		ProfileName:            "edge-143",
		UserAgent:              openAIImageBackendUserAgent,
		SecCHUA:                openAIImageBackendSecCHUA,
		SecCHUAArch:            openAIImageBackendSecCHUAArch,
		SecCHUABitness:         openAIImageBackendSecCHUABitness,
		SecCHUAFullVersion:     openAIImageBackendSecCHUAFullVersion,
		SecCHUAFullVersionList: openAIImageBackendSecCHUAFullList,
		SecCHUAMobile:          openAIImageBackendSecCHUAMobile,
		SecCHUAModel:           openAIImageBackendSecCHUAModel,
		SecCHUAPlatform:        openAIImageBackendSecCHUAPlatform,
		SecCHUAPlatformVersion: openAIImageBackendSecCHUAPlatformVer,
		AcceptLanguage:         openAIImageBackendAcceptLanguage,
		OAILanguage:            openAIImageBackendLanguage,
		OAIClientVersion:       openAIImageBackendClientVersion,
		OAIClientBuildNumber:   openAIImageBackendClientBuildNumber,
		IsDarkMode:             false,
		TimeSinceLoadedMS:      200,
		PageHeight:             900,
		PageWidth:              1440,
		PixelRatio:             1,
		ScreenHeight:           1080,
		ScreenWidth:            1920,
		Impersonate:            "edge143",
	}
}

func applyOpenAIWebFingerprintHeaders(headers http.Header, fp OpenAIWebFingerprint) {
	if headers == nil {
		return
	}
	setTrimmedHeader(headers, "User-Agent", fp.UserAgent)
	setTrimmedHeader(headers, "Accept-Language", fp.AcceptLanguage)
	setTrimmedHeader(headers, "Sec-Ch-Ua", fp.SecCHUA)
	setTrimmedHeader(headers, "Sec-Ch-Ua-Arch", fp.SecCHUAArch)
	setTrimmedHeader(headers, "Sec-Ch-Ua-Bitness", fp.SecCHUABitness)
	setTrimmedHeader(headers, "Sec-Ch-Ua-Full-Version", fp.SecCHUAFullVersion)
	setTrimmedHeader(headers, "Sec-Ch-Ua-Full-Version-List", fp.SecCHUAFullVersionList)
	setTrimmedHeader(headers, "Sec-Ch-Ua-Mobile", fp.SecCHUAMobile)
	setTrimmedHeader(headers, "Sec-Ch-Ua-Model", fp.SecCHUAModel)
	setTrimmedHeader(headers, "Sec-Ch-Ua-Platform", fp.SecCHUAPlatform)
	setTrimmedHeader(headers, "Sec-Ch-Ua-Platform-Version", fp.SecCHUAPlatformVersion)
	setTrimmedHeader(headers, "oai-language", fp.OAILanguage)
	setTrimmedHeader(headers, "oai-client-version", fp.OAIClientVersion)
	setTrimmedHeader(headers, "oai-client-build-number", fp.OAIClientBuildNumber)
}

func openAIWebClientContextualInfo(fp OpenAIWebFingerprint) map[string]any {
	return map[string]any{
		"is_dark_mode":      fp.IsDarkMode,
		"time_since_loaded": fp.TimeSinceLoadedMS,
		"page_height":       fp.PageHeight,
		"page_width":        fp.PageWidth,
		"pixel_ratio":       fp.PixelRatio,
		"screen_height":     fp.ScreenHeight,
		"screen_width":      fp.ScreenWidth,
		"app_name":          "chatgpt.com",
	}
}

func openAIWebFingerprintFromHeaders(headers http.Header) OpenAIWebFingerprint {
	fp := DefaultOpenAIWebFingerprint()
	if headers == nil {
		return fp
	}
	if userAgent := strings.TrimSpace(headers.Get("User-Agent")); userAgent != "" {
		fp.UserAgent = userAgent
	}
	if acceptLanguage := strings.TrimSpace(headers.Get("Accept-Language")); acceptLanguage != "" {
		fp.AcceptLanguage = acceptLanguage
	}
	return fp
}

func setTrimmedHeader(headers http.Header, key string, value string) {
	if value = strings.TrimSpace(value); value != "" {
		headers.Set(key, value)
	}
}
