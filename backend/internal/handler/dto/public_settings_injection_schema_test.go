package dto

import (
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// TestPublicSettingsContracts_SchemaDoesNotDrift guarantees the service view,
// public handler DTO, and SSR injection payload stay in one public contract.
//
// Why this test exists: the original drift check only verified that injection
// covered DTO JSON keys. It could not detect an injection-only field, so
// FrontendAccessVerificationEnabled existed in the injection payload while it
// was absent from service.PublicSettings and dto.PublicSettings.
func TestPublicSettingsContracts_SchemaDoesNotDrift(t *testing.T) {
	serviceFields := fieldNames(reflect.TypeOf(service.PublicSettings{}))
	dtoFields := fieldNames(reflect.TypeOf(PublicSettings{}))

	assertFieldsCovered(t,
		"service.PublicSettings", serviceFields,
		"dto.PublicSettings", dtoFields,
		nil,
	)
	assertFieldsCovered(t,
		"dto.PublicSettings", dtoFields,
		"service.PublicSettings", serviceFields,
		map[string]string{
			"SoraClientEnabled": "upstream-only field, not surfaced by this fork's service",
			"ServerTimezone":    "derived by the public handler and injection builder",
			"ServerUTCOffset":   "derived by the public handler and injection builder",
		},
	)

	dtoJSON := jsonTags(reflect.TypeOf(PublicSettings{}))
	injectionJSON := jsonTags(reflect.TypeOf(service.PublicSettingsInjectionPayload{}))
	assertFieldsCovered(t,
		"service.PublicSettingsInjectionPayload JSON", injectionJSON,
		"dto.PublicSettings JSON", dtoJSON,
		nil,
	)
	assertFieldsCovered(t,
		"dto.PublicSettings JSON", dtoJSON,
		"service.PublicSettingsInjectionPayload JSON", injectionJSON,
		map[string]string{
			"sora_client_enabled":                 "upstream-only field, not used on this fork",
			"force_email_on_third_party_signup": "auth-source default, not injected via SSR",
		},
	)

	for contract, typ := range map[string]reflect.Type{
		"service.PublicSettings":                 reflect.TypeOf(service.PublicSettings{}),
		"dto.PublicSettings":                     reflect.TypeOf(PublicSettings{}),
		"service.PublicSettingsInjectionPayload": reflect.TypeOf(service.PublicSettingsInjectionPayload{}),
	} {
		field, ok := typ.FieldByName("FrontendAccessVerificationEnabled")
		if !ok {
			t.Errorf("%s is missing FrontendAccessVerificationEnabled", contract)
			continue
		}
		if field.Type.Kind() != reflect.Bool {
			t.Errorf("%s.FrontendAccessVerificationEnabled must be bool, got %s", contract, field.Type)
		}
		if contract != "service.PublicSettings" {
			if got := strings.SplitN(field.Tag.Get("json"), ",", 2)[0]; got != "frontend_access_verification_enabled" {
				t.Errorf("%s.FrontendAccessVerificationEnabled JSON tag = %q, want %q", contract, got, "frontend_access_verification_enabled")
			}
		}
	}
}

func TestPublicSettingsContracts_DoNotExposeCaptchaSecrets(t *testing.T) {
	for contract, typ := range map[string]reflect.Type{
		"dto.PublicSettings":                     reflect.TypeOf(PublicSettings{}),
		"service.PublicSettingsInjectionPayload": reflect.TypeOf(service.PublicSettingsInjectionPayload{}),
	} {
		keys := jsonTags(typ)
		for _, forbidden := range []string{"turnstile_secret_key", "geetest_captcha_key"} {
			if _, ok := keys[forbidden]; ok {
				t.Errorf("%s must not expose secret JSON field %q", contract, forbidden)
			}
		}
	}

	serviceFields := fieldNames(reflect.TypeOf(service.PublicSettings{}))
	for _, forbidden := range []string{"TurnstileSecretKey", "GeetestCaptchaKey"} {
		if _, ok := serviceFields[forbidden]; ok {
			t.Errorf("service.PublicSettings must not expose secret field %s", forbidden)
		}
	}
}

func assertFieldsCovered(
	t *testing.T,
	sourceName string,
	source map[string]struct{},
	targetName string,
	target map[string]struct{},
	exclusions map[string]string,
) {
	t.Helper()

	missing := make([]string, 0)
	for key := range source {
		if _, ok := target[key]; ok {
			continue
		}
		if _, allowed := exclusions[key]; allowed {
			continue
		}
		missing = append(missing, key)
	}
	if len(missing) == 0 {
		return
	}

	sort.Strings(missing)
	t.Errorf("%s is missing fields present on %s: %s", targetName, sourceName, strings.Join(missing, ", "))
}

func fieldNames(t reflect.Type) map[string]struct{} {
	out := make(map[string]struct{})
	for i := 0; i < t.NumField(); i++ {
		out[t.Field(i).Name] = struct{}{}
	}
	return out
}

func jsonTags(t reflect.Type) map[string]struct{} {
	out := make(map[string]struct{})
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		tag := field.Tag.Get("json")
		if tag == "" || tag == "-" {
			continue
		}
		name := strings.SplitN(tag, ",", 2)[0]
		if name == "" {
			continue
		}
		out[name] = struct{}{}
	}
	return out
}
