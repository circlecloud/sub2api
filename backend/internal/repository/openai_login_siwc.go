package repository

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

const (
	openAILoginSIWCPageConsent     = "sign_in_with_chatgpt_consent"
	openAILoginSIWCDynamicGrantURL = "https://auth.openai.com/api/accounts/dynamic-agent-clients/consent/grant"
	openAILoginSIWCAvailabilityURL = "https://auth.openai.com/api/accounts/consent/availability"
	openAILoginSIWCResource        = "https://api.openai.com/v1"
)

func openAILoginSIWCManualRequired(message string) error {
	return infraerrors.New(http.StatusConflict, "OPENAI_SIWC_MANUAL_AUTH_REQUIRED", message+"; use manual authorization")
}

func openAILoginSIWCAuthURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host == "auth.openai.com" && u.User == nil && u.Fragment == ""
}

func openAILoginSIWCPagePayload(resp *openAILoginHTTPResponse) map[string]any {
	return openAILoginAnyMap(openAILoginAnyMap(openAILoginResponseMap(resp)["page"])["payload"])
}

func openAILoginSIWCMetadata(resp *openAILoginHTTPResponse) map[string]any {
	return openAILoginAnyMap(openAILoginResponseMap(resp)["oai-client-auth-session"])
}

// Workspace POST routing responses must be fetched once before interpreting consent metadata.
func (f *openAILoginToOAuthFlow) getSIWCConsentRoute(ctx context.Context, session openAILoginHTTPSession, route *openAILoginHTTPResponse) (*openAILoginHTTPResponse, error) {
	target, err := openAILoginSIWCResponseURL(route)
	if err != nil {
		return nil, err
	}
	metadata := openAILoginSIWCMetadata(route)
	_, inline := metadata["oauth_resource_consent"]
	if inline {
		if target != "" && !openAILoginSIWCAuthURL(target) {
			return nil, openAILoginSIWCManualRequired("authorization returned an unsupported consent destination")
		}
		return route, nil
	}
	if target != openAILoginAuthOrigin+"/sign-in-with-chatgpt/consent" {
		return nil, openAILoginSIWCManualRequired("authorization returned an unsupported consent destination")
	}
	if openAILoginMapString(openAILoginResponseMap(route), "method") != http.MethodGet {
		return nil, openAILoginSIWCManualRequired("authorization returned an unsupported consent routing method")
	}
	cookieMetadata := openAILoginToOAuthAuthSessionCookiePayload(session)
	expectedResource := openAILoginAnyMap(cookieMetadata["oauth_resource_consent"])
	if metadata == nil {
		metadata = cookieMetadata
	}
	expectedSession := openAILoginMapString(metadata, "session_id")
	if expectedSession == "" {
		expectedSession = openAILoginMapString(cookieMetadata, "session_id")
	}
	if expectedSession != "" {
		if err := openAILoginSIWCCheckAuthSession(session, route, expectedSession); err != nil {
			return nil, err
		}
	}
	resp, err := session.Get(ctx, openAILoginHTTPRequest{URL: target, Headers: openAILoginHTMLHeaders(openAILoginToOAuthWorkspaceSelectURL)})
	if err != nil {
		return nil, infraerrors.New(http.StatusBadGateway, service.OpenAILoginToOAuthAuthorizationFailedReason, "failed to request SIWC consent page")
	}
	if resp == nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if resp != nil && resp.StatusCode >= 300 && resp.StatusCode < 400 {
			return nil, openAILoginSIWCManualRequired("SIWC consent page returned an unsupported redirect")
		}
		return nil, openAILoginToOAuthUpstreamError(resp, service.OpenAILoginToOAuthAuthorizationFailedReason, "SIWC consent page returned a non-success response")
	}
	if openAILoginResponseURL(resp, target) != target {
		return nil, openAILoginSIWCManualRequired("SIWC consent page destination changed")
	}
	continuation, err := openAILoginSIWCResponseURL(resp)
	if err != nil {
		return nil, err
	}
	if continuation != "" && continuation != target {
		return nil, openAILoginSIWCManualRequired("SIWC consent page continuation changed")
	}
	pageType := openAILoginExtractPageType(resp)
	if pageType != "" && pageType != openAILoginSIWCPageConsent {
		return nil, openAILoginSIWCManualRequired("SIWC consent page returned an unsupported page")
	}
	if _, routing := openAILoginResponseMap(resp)["method"]; routing && openAILoginSIWCMetadata(resp) == nil {
		return nil, openAILoginSIWCManualRequired("SIWC consent page repeated a routing response")
	}
	if err := f.inspectSIWCResponse(session, resp); err != nil {
		return nil, err
	}
	if expectedSession != "" {
		if err := openAILoginSIWCCheckAuthSession(session, resp, expectedSession); err != nil {
			return nil, err
		}
	}
	if openAILoginSIWCVersion(expectedResource["version"], 2) {
		if err := openAILoginSIWCCheckResourceState(resp, expectedResource); err != nil {
			return nil, err
		}
		// Consent uses the current cookie when the fetched page has no metadata object.
		if openAILoginSIWCMetadata(resp) == nil {
			if err := openAILoginSIWCCheckResourceMetadata(openAILoginToOAuthAuthSessionCookiePayload(session), expectedResource); err != nil {
				return nil, err
			}
		}
	}
	return resp, nil
}

// All candidates remain ephemeral and are passed to the common callback validator.
func (f *openAILoginToOAuthFlow) inspectSIWCResponse(session openAILoginHTTPSession, resp *openAILoginHTTPResponse) error {
	containers := []map[string]any{openAILoginResponseMap(resp), openAILoginSIWCPagePayload(resp), openAILoginSIWCMetadata(resp), openAILoginToOAuthAuthSessionCookiePayload(session)}
	for _, container := range containers {
		candidates := []string{openAILoginMapString(container, "openai_client_id")}
		for _, key := range []string{"pending_agent_registration", "oauth_resource_consent"} {
			candidates = append(candidates, openAILoginMapString(openAILoginAnyMap(container[key]), "client_id"))
		}
		for _, candidate := range candidates {
			if candidate == "" {
				continue
			}
			if candidate == "dynamic_agent_client" {
				continue
			}
			if f.boundClientID != "" && f.boundClientID != candidate {
				return openAILoginSIWCManualRequired("authorization client identifier does not match the account")
			}
			if len(f.candidateClientIDs) > 0 && f.candidateClientIDs[0] != candidate {
				return openAILoginSIWCManualRequired("authorization client identifiers do not match")
			}
			if len(f.candidateClientIDs) == 0 {
				f.candidateClientIDs = append(f.candidateClientIDs, candidate)
			}
		}
	}
	return nil
}

func (f *openAILoginToOAuthFlow) callbackFromURL(rawURL, redirectURI, expectedState string) (*service.OpenAILoginToOAuthAuthorizeResult, bool, error) {
	if f == nil || !f.siwc {
		return openAILoginToOAuthCallbackFromURL(rawURL, redirectURI, expectedState)
	}
	u, err := url.Parse(rawURL)
	redirect, redirectErr := url.Parse(redirectURI)
	if err != nil || redirectErr != nil || u.Scheme != redirect.Scheme || u.Host != redirect.Host || u.Path != redirect.Path {
		return nil, false, nil
	}
	if u.Query().Has("error") {
		// The common completion validates and reports OAuth errors from the original callback.
		return &service.OpenAILoginToOAuthAuthorizeResult{RedirectURL: rawURL, State: u.Query().Get("state")}, true, nil
	}
	return openAILoginToOAuthCallbackFromURL(rawURL, redirectURI, expectedState)
}

func (f *openAILoginToOAuthFlow) complete(result *service.OpenAILoginToOAuthAuthorizeResult, input service.OpenAILoginToOAuthAuthorizeInput) (*service.OpenAILoginToOAuthAuthorizeResult, error) {
	if result == nil || !f.siwc {
		return result, nil
	}
	u, err := url.Parse(result.RedirectURL)
	if err != nil {
		return nil, openAILoginSIWCManualRequired("invalid callback")
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return nil, openAILoginSIWCManualRequired("invalid callback parameters")
	}
	for _, values := range q {
		if len(values) != 1 {
			return nil, openAILoginSIWCManualRequired("duplicate callback parameters")
		}
	}
	result.CandidateClientIDs = append([]string(nil), f.candidateClientIDs...)
	if q.Has("error") {
		return result, nil
	}
	clientID := q.Get("client_id")
	if clientID == "" {
		clientID = input.ClientID
	}
	if clientID == "" || clientID == "dynamic_agent_client" {
		return nil, openAILoginSIWCManualRequired("registration callback did not include an issued client identifier")
	}
	if input.ClientID != "" && clientID != input.ClientID {
		return nil, openAILoginSIWCManualRequired("callback client identifier does not match the account")
	}
	for _, candidate := range f.candidateClientIDs {
		if candidate != clientID {
			return nil, openAILoginSIWCManualRequired("callback client identifier does not match authorization metadata")
		}
	}
	return result, nil
}

// Both upstream callback locations must describe the same original URI.
func openAILoginSIWCResponseURL(resp *openAILoginHTTPResponse) (string, error) {
	continueURL := openAILoginExtractContinueURL(resp)
	payloadURL := openAILoginMapString(openAILoginSIWCPagePayload(resp), "url")
	if continueURL != "" && payloadURL != "" && continueURL != payloadURL {
		return "", openAILoginSIWCManualRequired("authorization continuation locations do not match")
	}
	if payloadURL != "" {
		return payloadURL, nil
	}
	if continueURL != "" {
		return continueURL, nil
	}
	if resp != nil {
		return strings.TrimSpace(resp.Headers.Get("Location")), nil
	}
	return "", nil
}

func openAILoginSIWCCheckAuthSession(session openAILoginHTTPSession, resp *openAILoginHTTPResponse, expected string) error {
	for _, metadata := range []map[string]any{openAILoginSIWCMetadata(resp), openAILoginToOAuthAuthSessionCookiePayload(session)} {
		if id := openAILoginMapString(metadata, "session_id"); id != "" && id != expected {
			return openAILoginSIWCManualRequired("authorization session changed during consent")
		}
	}
	return nil
}

func openAILoginSIWCVersion(value any, expected int) bool {
	switch v := value.(type) {
	case float64:
		return v == float64(expected)
	case int:
		return v == expected
	case json.Number:
		n, err := v.Int64()
		return err == nil && n == int64(expected)
	}
	return false
}

func openAILoginSIWCStrings(value any) ([]string, bool) {
	var list []string
	switch v := value.(type) {
	case string:
		list = strings.Fields(v)
	case []string:
		list = v
	case []any:
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				return nil, false
			}
			list = append(list, s)
		}
	default:
		return nil, false
	}
	seen := map[string]bool{}
	for _, item := range list {
		if item == "" || strings.TrimSpace(item) != item || seen[item] {
			return nil, false
		}
		seen[item] = true
	}
	return list, len(list) > 0
}

func openAILoginSIWCSameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	set := map[string]bool{}
	for _, s := range a {
		set[s] = true
	}
	for _, s := range b {
		if !set[s] {
			return false
		}
	}
	return true
}

// This local compatibility mapping permits only the scopes requested by SIWC.
func openAILoginSIWCNonIdentityScope(kind string) string {
	switch kind {
	case "resource_invoke":
		return "resource.invoke"
	case "chatgpt_allowance":
		return "chatgpt.tokens.use.direct"
	case "offline_access":
		return "offline_access"
	default:
		return ""
	}
}

func openAILoginSIWCNonIdentityScopes(kind string, value any) ([]string, bool) {
	expected := openAILoginSIWCNonIdentityScope(kind)
	if expected == "" {
		return nil, false
	}
	switch scopes := value.(type) {
	case nil:
		return nil, true
	case []any:
		if len(scopes) == 0 {
			return nil, true
		}
	case []string:
		if len(scopes) == 0 {
			return nil, true
		}
	default:
		return nil, false
	}
	scopes, valid := openAILoginSIWCStrings(value)
	return scopes, valid && len(scopes) == 1 && scopes[0] == expected
}

func openAILoginSIWCSamePermissionScopes(a, b map[string]any) bool {
	permissionScopes := func(resource map[string]any) (map[string][]string, bool) {
		permissions, valid := resource["permissions"].([]any)
		if !valid {
			return nil, false
		}
		byKind := map[string][]string{}
		for _, raw := range permissions {
			permission := openAILoginAnyMap(raw)
			kind := openAILoginMapString(permission, "kind")
			if _, duplicate := byKind[kind]; duplicate {
				return nil, false
			}
			var scopes []string
			if kind == "identity" {
				scopes, valid = openAILoginSIWCStrings(permission["scopes"])
			} else {
				scopes, valid = openAILoginSIWCNonIdentityScopes(kind, permission["scopes"])
			}
			if !valid {
				return nil, false
			}
			byKind[kind] = scopes
		}
		return byKind, true
	}
	left, leftValid := permissionScopes(a)
	right, rightValid := permissionScopes(b)
	if !leftValid || !rightValid || len(left) != len(right) {
		return false
	}
	for kind, scopes := range left {
		other, present := right[kind]
		if !present || !openAILoginSIWCSameStrings(scopes, other) {
			return false
		}
	}
	return true
}

// Diagnostics contain fixed schema labels and counts of locally recognized scopes.
func openAILoginSIWCPermissionScopeError(message string, permission map[string]any) error {
	kind := openAILoginMapString(permission, "kind")
	switch kind {
	case "identity", "resource_invoke", "chatgpt_allowance", "offline_access":
	default:
		kind = "unknown"
	}
	metadata := map[string]string{"permission_kind": kind, "scopes_type": "missing"}
	var elements []any
	if value, exists := permission["scopes"]; exists {
		switch scopes := value.(type) {
		case nil:
			metadata["scopes_type"] = "null"
		case []any:
			metadata["scopes_type"] = "array"
			metadata["scopes_count"] = strconv.Itoa(len(scopes))
			elements = scopes
		case []string:
			metadata["scopes_type"] = "array"
			metadata["scopes_count"] = strconv.Itoa(len(scopes))
			for _, scope := range scopes {
				elements = append(elements, scope)
			}
		case string:
			metadata["scopes_type"] = "string"
		case map[string]any:
			metadata["scopes_type"] = "object"
		case bool:
			metadata["scopes_type"] = "boolean"
		case float64, json.Number, int:
			metadata["scopes_type"] = "number"
		default:
			metadata["scopes_type"] = "unknown"
		}
	}
	if metadata["scopes_type"] == "array" {
		known, matchingKind, unknown, nonString := 0, 0, 0, 0
		for _, raw := range elements {
			scope, stringValue := raw.(string)
			if !stringValue {
				nonString++
				continue
			}
			recognized := scope == "openid" || scope == "profile" || scope == "email"
			matchesKind := kind == "identity" && recognized
			for _, knownKind := range []string{"resource_invoke", "chatgpt_allowance", "offline_access"} {
				if scope == openAILoginSIWCNonIdentityScope(knownKind) {
					recognized = true
					matchesKind = kind == knownKind
				}
			}
			if recognized {
				known++
			} else {
				unknown++
			}
			if matchesKind {
				matchingKind++
			}
		}
		elementTypes := "empty"
		if len(elements) > 0 {
			switch nonString {
			case 0:
				elementTypes = "string"
			case len(elements):
				elementTypes = "non_string"
			default:
				elementTypes = "mixed"
			}
		}
		metadata["scopes_element_types"] = elementTypes
		metadata["scopes_known_count"] = strconv.Itoa(known)
		metadata["scopes_kind_match_count"] = strconv.Itoa(matchingKind)
		metadata["scopes_unknown_count"] = strconv.Itoa(unknown)
		metadata["scopes_non_string_count"] = strconv.Itoa(nonString)
	}
	return infraerrors.New(http.StatusConflict, "OPENAI_SIWC_MANUAL_AUTH_REQUIRED", message+"; use manual authorization").WithMetadata(metadata)
}

func openAILoginSIWCPermissions(resource map[string]any) ([]string, error) {
	if openAILoginMapString(resource, "resource") != openAILoginSIWCResource {
		return nil, openAILoginSIWCManualRequired("unsupported authorization resource")
	}
	permissions, ok := resource["permissions"].([]any)
	if !ok || len(permissions) == 0 {
		return nil, openAILoginSIWCManualRequired("authorization permissions are missing")
	}
	kinds := []string{}
	seen := map[string]bool{}
	for _, raw := range permissions {
		permission := openAILoginAnyMap(raw)
		kind := openAILoginMapString(permission, "kind")
		if seen[kind] {
			return nil, openAILoginSIWCManualRequired("duplicate authorization permission")
		}
		seen[kind] = true
		switch kind {
		case "identity":
			scopes, valid := openAILoginSIWCStrings(permission["scopes"])
			if !valid {
				return nil, openAILoginSIWCPermissionScopeError("identity permission scopes are missing", permission)
			}
			for _, scope := range scopes {
				if scope != "openid" && scope != "profile" && scope != "email" {
					return nil, openAILoginSIWCPermissionScopeError("unsupported identity permission scope", permission)
				}
			}
		case "resource_invoke", "chatgpt_allowance", "offline_access":
			if _, valid := openAILoginSIWCNonIdentityScopes(kind, permission["scopes"]); !valid {
				return nil, openAILoginSIWCPermissionScopeError("unsupported permission scope structure", permission)
			}
		default:
			return nil, openAILoginSIWCPermissionScopeError("unsupported authorization permission", permission)
		}
		kinds = append(kinds, kind)
	}
	return kinds, nil
}

// Optional resource metadata must keep describing the consent that was submitted.
// Direct external_url responses may omit it entirely.
func openAILoginSIWCCheckResourceState(resp *openAILoginHTTPResponse, expected map[string]any) error {
	contextValue := openAILoginMapString(openAILoginAnyMap(expected["selection"]), "context")
	if raw, present := openAILoginResponseMap(resp)["context"]; present {
		if value, ok := raw.(string); !ok || value != contextValue {
			return openAILoginSIWCManualRequired("resource consent context changed")
		}
	}
	return openAILoginSIWCCheckResourceMetadata(openAILoginSIWCMetadata(resp), expected)
}

func openAILoginSIWCCheckResourceMetadata(returnedMetadata, expected map[string]any) error {
	contextValue := openAILoginMapString(openAILoginAnyMap(expected["selection"]), "context")
	if raw, present := returnedMetadata["context"]; present {
		if value, ok := raw.(string); !ok || value != contextValue {
			return openAILoginSIWCManualRequired("resource consent context changed")
		}
	}
	raw, present := returnedMetadata["oauth_resource_consent"]
	if !present {
		return nil
	}
	returnedResource := openAILoginAnyMap(raw)
	returnedKinds, permissionErr := openAILoginSIWCPermissions(returnedResource)
	returnedSelection := openAILoginAnyMap(returnedResource["selection"])
	returnedRequired, requiredValid := openAILoginSIWCStrings(returnedSelection["required_permissions"])
	expectedKinds, expectedErr := openAILoginSIWCPermissions(expected)
	expectedRequired, expectedValid := openAILoginSIWCStrings(openAILoginAnyMap(expected["selection"])["required_permissions"])
	if permissionErr != nil || expectedErr != nil || !expectedValid || !openAILoginSIWCVersion(returnedResource["version"], 2) || openAILoginMapString(returnedResource, "client_id") != openAILoginMapString(expected, "client_id") || openAILoginMapString(returnedSelection, "context") != contextValue || !requiredValid || !openAILoginSIWCSameStrings(returnedKinds, expectedKinds) || !openAILoginSIWCSameStrings(returnedRequired, expectedRequired) || !openAILoginSIWCSamePermissionScopes(returnedResource, expected) {
		return openAILoginSIWCManualRequired("resource consent context or permissions changed")
	}
	return nil
}

func (c *openAILoginToOAuthClient) runSIWCConsent(ctx context.Context, session openAILoginHTTPSession, resp *openAILoginHTTPResponse, referer string, input service.OpenAILoginToOAuthAuthorizeInput, flow *openAILoginToOAuthFlow) (string, error) {
	metadata := openAILoginSIWCMetadata(resp)
	// A cookie can supply current metadata when the JSON page omitted it entirely.
	if metadata == nil {
		metadata = openAILoginToOAuthAuthSessionCookiePayload(session)
	}
	authSessionID := openAILoginMapString(metadata, "session_id")
	if cookieSessionID := openAILoginMapString(openAILoginToOAuthAuthSessionCookiePayload(session), "session_id"); cookieSessionID != "" && cookieSessionID != authSessionID {
		return "", openAILoginSIWCManualRequired("authorization session metadata does not match the current cookie")
	}
	if authSessionID == "" {
		return "", openAILoginSIWCManualRequired("authorization session is missing")
	}
	resource := openAILoginAnyMap(metadata["oauth_resource_consent"])
	kinds, err := openAILoginSIWCPermissions(resource)
	if err != nil {
		return "", err
	}
	clientID := openAILoginMapString(resource, "client_id")
	if clientID == "" || len(flow.candidateClientIDs) == 0 || clientID != flow.candidateClientIDs[0] || (input.ClientID != "" && input.ClientID != clientID) {
		return "", openAILoginSIWCManualRequired("authorization client identifier is missing or inconsistent")
	}
	if continuation := openAILoginExtractContinueURL(resp); openAILoginSIWCAuthURL(continuation) {
		referer = continuation
	}
	if !openAILoginSIWCAuthURL(referer) || !strings.Contains(referer, "/sign-in-with-chatgpt/") {
		referer = openAILoginAuthOrigin + "/sign-in-with-chatgpt/consent"
	}
	var grant *openAILoginHTTPResponse
	if raw, present := metadata["pending_agent_registration"]; present {
		registration := openAILoginAnyMap(raw)
		if !openAILoginSIWCVersion(registration["version"], 1) || !openAILoginSIWCVersion(resource["version"], 1) || openAILoginMapString(registration, "client_id") != clientID || strings.TrimSpace(input.AgentName) == "" {
			return "", openAILoginSIWCManualRequired("unsupported dynamic registration metadata")
		}
		if hint := openAILoginMapString(registration, "agent_name_hint"); hint != "" && hint != input.AgentName {
			return "", openAILoginSIWCManualRequired("dynamic registration application name does not match")
		}
		grant, err = openAILoginSIWCPost(ctx, session, openAILoginSIWCDynamicGrantURL, referer, map[string]any{"auth_session_id": authSessionID, "agent_name": input.AgentName})
	} else {
		if !openAILoginSIWCVersion(resource["version"], 2) {
			return "", openAILoginSIWCManualRequired("unsupported resource consent metadata")
		}
		selection := openAILoginAnyMap(resource["selection"])
		contextValue := openAILoginMapString(selection, "context")
		required, valid := openAILoginSIWCStrings(selection["required_permissions"])
		if !valid || contextValue == "" {
			return "", openAILoginSIWCManualRequired("resource consent selection is missing")
		}
		permitted := map[string]bool{}
		for _, kind := range kinds {
			permitted[kind] = true
		}
		if len(required) != len(kinds) {
			return "", openAILoginSIWCManualRequired("resource consent permissions do not match")
		}
		for _, kind := range required {
			if !permitted[kind] {
				return "", openAILoginSIWCManualRequired("resource consent permissions do not match")
			}
		}
		availability, postErr := openAILoginSIWCPost(ctx, session, openAILoginSIWCAvailabilityURL, referer, map[string]any{"auth_session_id": authSessionID, "context": contextValue})
		if postErr != nil {
			return "", postErr
		}
		if err := flow.inspectSIWCResponse(session, availability); err != nil {
			return "", err
		}
		if err := openAILoginSIWCCheckAuthSession(session, availability, authSessionID); err != nil {
			return "", err
		}
		returnedMetadata := openAILoginSIWCMetadata(availability)
		if err := openAILoginSIWCCheckResourceState(availability, resource); err != nil {
			return "", err
		}
		actual := openAILoginAnyMap(returnedMetadata["oauth_consent_availability"])
		if actual == nil {
			actual = openAILoginAnyMap(openAILoginResponseMap(availability)["oauth_consent_availability"])
		}
		if openAILoginMapString(actual, "context") != contextValue {
			return "", openAILoginSIWCManualRequired("resource consent availability context is missing or changed")
		}
		entries, valid := actual["permissions"].([]any)
		available := map[string]bool{}
		if !valid {
			return "", openAILoginSIWCManualRequired("unsupported resource consent availability")
		}
		for _, raw := range entries {
			permission := openAILoginAnyMap(raw)
			kind := openAILoginMapString(permission, "kind")
			if !permitted[kind] || available[kind] || openAILoginMapString(permission, "availability") != "available" {
				return "", openAILoginSIWCManualRequired("resource consent permission is unavailable")
			}
			available[kind] = true
		}
		for _, kind := range required {
			if !available[kind] {
				return "", openAILoginSIWCManualRequired("resource consent permission availability is missing")
			}
		}
		grant, err = openAILoginSIWCPost(ctx, session, openAILoginToOAuthConsentGrantURL, referer, map[string]any{"auth_session_id": authSessionID, "permission_selection": map[string]any{"context": contextValue, "selected_permissions": required}})
		if err == nil {
			if consistencyErr := openAILoginSIWCCheckResourceState(grant, resource); consistencyErr != nil {
				return "", consistencyErr
			}
		}
	}
	if err != nil {
		return "", err
	}
	if err := openAILoginSIWCCheckAuthSession(session, grant, authSessionID); err != nil {
		return "", err
	}
	if err := flow.inspectSIWCResponse(session, grant); err != nil {
		return "", err
	}
	flow.pendingResponse = grant
	next, err := openAILoginSIWCResponseURL(grant)
	if err != nil {
		return "", err
	}
	if next == "" {
		next = openAILoginResponseURL(grant, referer)
	}
	return next, nil
}

func openAILoginSIWCPost(ctx context.Context, session openAILoginHTTPSession, endpoint, referer string, body map[string]any) (*openAILoginHTTPResponse, error) {
	resp, err := session.PostJSON(ctx, openAILoginHTTPRequest{URL: endpoint, Headers: openAILoginMergeHeaders(openAILoginJSONHeaders(referer), http.Header{"Origin": []string{openAILoginAuthOrigin}}), JSON: body})
	if err != nil {
		return nil, infraerrors.New(http.StatusBadGateway, service.OpenAILoginToOAuthAuthorizationFailedReason, "failed to submit SIWC authorization")
	}
	if resp == nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, openAILoginToOAuthUpstreamError(resp, service.OpenAILoginToOAuthAuthorizationFailedReason, "SIWC authorization returned a non-success response")
	}
	return resp, nil
}
