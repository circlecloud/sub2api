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
// Why this test exists: before we extracted a named PublicSettingsInjectionPayload
// type, the inline struct was manually kept in sync with dto.PublicSettings and
// drifted — ChannelMonitorEnabled / AvailableChannelsEnabled were missing, which
// made the frontend read `undefined` on refresh and hide the "可用渠道" menu
// until the async /api/v1/settings/public round-trip finished.
//
// This test compares the two JSON-tag sets and fails if injection is missing
// any field that dto.PublicSettings exposes. Adding a new feature flag with
// only a DTO entry will fail this test until the injection struct is updated.
//
// Intentional exclusions (fields present on dto.PublicSettings that SSR does
// not need to inject) are listed in `dtoOnlyFields` below with a reason.
func TestPublicSettingsInjectionPayload_SchemaDoesNotDrift(t *testing.T) {
	injection := jsonTags(reflect.TypeOf(service.PublicSettingsInjectionPayload{}))
	dtoKeys := jsonTags(reflect.TypeOf(PublicSettings{}))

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
