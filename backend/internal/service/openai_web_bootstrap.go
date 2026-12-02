package service

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
)

type OpenAIWebBootstrapInfo struct {
	ScriptSources []string
	DataBuild     string
	HTMLHash      string
	FetchedAt     time.Time
}

const openAIWebBootstrapCacheTTL = 10 * time.Minute
const openAIWebBootstrapFailureTTL = time.Minute
const openAIWebBootstrapMaxBodyBytes int64 = 2 << 20
const defaultOpenAIWebSentinelScript = "https://chatgpt.com/backend-api/sentinel/sdk.js"

var (
	openAIWebBootstrapScriptDataBuildRe = regexp.MustCompile(`c/[^/]*/_`)
	openAIWebBootstrapCacheMu           sync.Mutex
	openAIWebBootstrapCache             = map[string]OpenAIWebBootstrapInfo{}
	openAIWebBootstrapFailureCache      = map[string]time.Time{}
)

func ParseOpenAIWebBootstrapInfo(htmlContent string) OpenAIWebBootstrapInfo {
	info := OpenAIWebBootstrapInfo{
		ScriptSources: make([]string, 0),
		FetchedAt:     time.Now(),
	}
	sum := sha256.Sum256([]byte(htmlContent))
	info.HTMLHash = hex.EncodeToString(sum[:])[:16]

	tokenizer := html.NewTokenizer(strings.NewReader(htmlContent))
	for {
		tokenType := tokenizer.Next()
		switch tokenType {
		case html.ErrorToken:
			if tokenizer.Err() != nil && tokenizer.Err() != io.EOF {
				ensureOpenAIWebBootstrapFallback(&info)
				return info
			}
			ensureOpenAIWebBootstrapFallback(&info)
			return info
		case html.StartTagToken, html.SelfClosingTagToken:
			token := tokenizer.Token()
			switch {
			case strings.EqualFold(token.Data, "script"):
				if src := normalizeOpenAIWebScriptSource(openAIWebTokenAttr(token, "src")); src != "" {
					info.ScriptSources = append(info.ScriptSources, src)
				}
			case strings.EqualFold(token.Data, "html") && info.DataBuild == "":
				info.DataBuild = strings.TrimSpace(openAIWebTokenAttr(token, "data-build"))
			}
		}
	}
}

func cacheOpenAIWebBootstrapInfo(userAgent string, info OpenAIWebBootstrapInfo) {
	ensureOpenAIWebBootstrapFallback(&info)
	if info.FetchedAt.IsZero() {
		info.FetchedAt = time.Now()
	}
	key := openAIWebBootstrapCacheKey(userAgent)
	openAIWebBootstrapCacheMu.Lock()
	openAIWebBootstrapCache[key] = cloneOpenAIWebBootstrapInfo(info)
	delete(openAIWebBootstrapFailureCache, key)
	openAIWebBootstrapCacheMu.Unlock()
}

func cachedOpenAIWebBootstrapInfo(userAgent string) (OpenAIWebBootstrapInfo, bool) {
	key := openAIWebBootstrapCacheKey(userAgent)
	openAIWebBootstrapCacheMu.Lock()
	info, ok := openAIWebBootstrapCache[key]
	if ok && time.Since(info.FetchedAt) > openAIWebBootstrapCacheTTL {
		delete(openAIWebBootstrapCache, key)
		ok = false
	}
	openAIWebBootstrapCacheMu.Unlock()
	if !ok {
		return OpenAIWebBootstrapInfo{}, false
	}
	return cloneOpenAIWebBootstrapInfo(info), true
}

func markOpenAIWebBootstrapFailure(userAgent string) {
	openAIWebBootstrapCacheMu.Lock()
	openAIWebBootstrapFailureCache[openAIWebBootstrapCacheKey(userAgent)] = time.Now()
	openAIWebBootstrapCacheMu.Unlock()
}

func recentOpenAIWebBootstrapFailure(userAgent string) bool {
	key := openAIWebBootstrapCacheKey(userAgent)
	openAIWebBootstrapCacheMu.Lock()
	failedAt, ok := openAIWebBootstrapFailureCache[key]
	if ok && time.Since(failedAt) > openAIWebBootstrapFailureTTL {
		delete(openAIWebBootstrapFailureCache, key)
		ok = false
	}
	openAIWebBootstrapCacheMu.Unlock()
	return ok
}

func fallbackOpenAIWebBootstrapInfo() OpenAIWebBootstrapInfo {
	return OpenAIWebBootstrapInfo{
		ScriptSources: []string{defaultOpenAIWebSentinelScript},
		FetchedAt:     time.Now(),
	}
}

func validOpenAIWebBootstrapInfo(info OpenAIWebBootstrapInfo) bool {
	if strings.TrimSpace(info.DataBuild) != "" {
		return true
	}
	for _, src := range info.ScriptSources {
		if strings.TrimSpace(src) != "" && strings.TrimSpace(src) != defaultOpenAIWebSentinelScript {
			return true
		}
	}
	return false
}

func openAIWebTokenAttr(token html.Token, key string) string {
	for _, attr := range token.Attr {
		if strings.EqualFold(attr.Key, key) {
			return strings.TrimSpace(attr.Val)
		}
	}
	return ""
}

func ensureOpenAIWebBootstrapFallback(info *OpenAIWebBootstrapInfo) {
	if info == nil {
		return
	}
	if len(info.ScriptSources) == 0 {
		info.ScriptSources = []string{defaultOpenAIWebSentinelScript}
	}
	if info.DataBuild == "" {
		for _, src := range info.ScriptSources {
			if match := openAIWebBootstrapScriptDataBuildRe.FindString(src); match != "" {
				info.DataBuild = match
				break
			}
		}
	}
}

func normalizeOpenAIWebScriptSource(src string) string {
	src = strings.TrimSpace(src)
	if src == "" {
		return ""
	}
	if strings.HasPrefix(src, "//") {
		src = "https:" + src
	}
	parsed, err := url.Parse(src)
	if err != nil {
		return ""
	}
	if parsed.IsAbs() {
		if !strings.EqualFold(parsed.Scheme, "https") {
			return ""
		}
		return parsed.String()
	}
	base, _ := url.Parse("https://chatgpt.com/")
	return base.ResolveReference(parsed).String()
}

func openAIWebBootstrapCacheKey(userAgent string) string {
	return strings.TrimSpace(userAgent)
}

func cloneOpenAIWebBootstrapInfo(info OpenAIWebBootstrapInfo) OpenAIWebBootstrapInfo {
	info.ScriptSources = append([]string(nil), info.ScriptSources...)
	return info
}
