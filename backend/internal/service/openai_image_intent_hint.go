package service

import "github.com/gin-gonic/gin"

// 请求级 hint 仅限 HTTP：缺失表示 unknown，false/true 都表示已完成 canonical 判定。
const openAIImageIntentHintContextKey = "openai_image_intent_hint"

type openAIImageIntentClassifier func(endpoint string, requestedModel string, body []byte) bool

// SetOpenAIImageIntentHint 只写入请求级 canonical 判定，不记录 attempt-local 结果。
func SetOpenAIImageIntentHint(c *gin.Context, imageIntent bool) {
	if c == nil || GetOpenAIClientTransport(c) != OpenAIClientTransportHTTP {
		return
	}
	c.Set(openAIImageIntentHintContextKey, imageIntent)
}

// SetOpenAIImageIntentHintIfUnknown seeds a canonical hint without replacing a value
// already established by an Images, Responses, or WebSocket caller.
func SetOpenAIImageIntentHintIfUnknown(c *gin.Context, imageIntent bool) {
	if _, known := getOpenAIImageIntentHint(c); known {
		return
	}
	SetOpenAIImageIntentHint(c, imageIntent)
}

func getOpenAIImageIntentHint(c *gin.Context) (imageIntent bool, known bool) {
	if c == nil || GetOpenAIClientTransport(c) != OpenAIClientTransportHTTP {
		return false, false
	}
	value, ok := c.Get(openAIImageIntentHintContextKey)
	if !ok {
		return false, false
	}
	imageIntent, ok = value.(bool)
	return imageIntent, ok
}

func promoteOpenAIImageIntentHint(c *gin.Context, candidate bool) (imageIntent bool, known bool) {
	if imageIntent, known = getOpenAIImageIntentHint(c); known || !candidate {
		return imageIntent, known
	}
	SetOpenAIImageIntentHint(c, true)
	if imageIntent, known = getOpenAIImageIntentHint(c); known {
		return imageIntent, true
	}
	// 非 HTTP transport 不持有请求级 hint，但当前 attempt 仍可使用命中的 true。
	return true, false
}

func resolveOpenAIImageIntentHintState(
	c *gin.Context,
	requestedModel string,
	canonicalBody []byte,
	classify openAIImageIntentClassifier,
) (imageIntent bool, known bool) {
	if imageIntent, known = getOpenAIImageIntentHint(c); known {
		return imageIntent, true
	}
	return promoteOpenAIImageIntentHint(c, classify(openAIResponsesEndpoint, requestedModel, canonicalBody))
}

func resolveOpenAIImageIntentHint(
	c *gin.Context,
	requestedModel string,
	canonicalBody []byte,
	classify openAIImageIntentClassifier,
) bool {
	imageIntent, _ := resolveOpenAIImageIntentHintState(c, requestedModel, canonicalBody, classify)
	return imageIntent
}

func resolveOpenAIImageIntentForAttempt(
	c *gin.Context,
	canonicalModel string,
	canonicalBody []byte,
	attemptModel string,
	attemptBody []byte,
	attemptImageIntentInvalidated bool,
	classify openAIImageIntentClassifier,
) bool {
	imageIntent, _, _ := resolveOpenAIImageIntentForAttemptState(
		c,
		canonicalModel,
		canonicalBody,
		attemptModel,
		attemptBody,
		attemptImageIntentInvalidated,
		classify,
	)
	return imageIntent
}

func resolveOpenAIImageIntentForAttemptState(
	c *gin.Context,
	canonicalModel string,
	canonicalBody []byte,
	attemptModel string,
	attemptBody []byte,
	attemptImageIntentInvalidated bool,
	classify openAIImageIntentClassifier,
) (imageIntent bool, known bool, explicitCanonical bool) {
	if hintedIntent, hintedKnown := getOpenAIImageIntentHint(c); hintedKnown && !hintedIntent {
		// An explicit false hint is authoritative for every account attempt.
		return false, true, false
	}

	explicitCanonical = IsExplicitImageGenerationIntent(openAIResponsesEndpoint, canonicalModel, canonicalBody)
	imageIntent, known = resolveOpenAIImageIntentHintState(c, canonicalModel, canonicalBody, classify)
	if !attemptImageIntentInvalidated || explicitCanonical {
		return imageIntent, known, explicitCanonical
	}

	// Account policy and model/body rewrites are attempt-local. A passive
	// canonical image_gen declaration may disappear for this account, so use the
	// final attempt model/body without writing a heuristic false back to the
	// request-level hint. Native canonical image intent remains authoritative.
	if classify(openAIResponsesEndpoint, attemptModel, attemptBody) {
		return true, true, false
	}
	return false, false, false
}

func promoteOpenAIImageIntentBoundary(c *gin.Context, boundary openAIImageIntentBoundary, candidate bool) openAIImageIntentBoundary {
	if boundary.known {
		return boundary
	}
	if value, known := promoteOpenAIImageIntentHint(c, candidate); known {
		return openAIImageIntentBoundary{known: true, value: value}
	}
	if candidate {
		return openAIImageIntentBoundary{known: true, value: true}
	}
	return boundary
}

func upgradeOpenAIImageIntentBoundaryFromUpstream(
	c *gin.Context,
	boundary openAIImageIntentBoundary,
	statusCode int,
	body []byte,
) openAIImageIntentBoundary {
	if boundary.known || !isOpenAIImageRateLimitError(statusCode, body) {
		return boundary
	}
	return promoteOpenAIImageIntentBoundary(c, boundary, true)
}
