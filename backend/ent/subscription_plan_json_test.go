package ent

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSubscriptionPlanJSONIncludesFalseBooleans(t *testing.T) {
	plan := &SubscriptionPlan{
		ForSale:      false,
		ResetEnabled: false,
	}

	payload, err := json.Marshal(plan)
	require.NoError(t, err)

	var decoded map[string]any
	require.NoError(t, json.Unmarshal(payload, &decoded))
	require.Contains(t, decoded, "for_sale")
	require.Equal(t, false, decoded["for_sale"])
	require.Contains(t, decoded, "reset_enabled")
	require.Equal(t, false, decoded["reset_enabled"])
}

func TestSubscriptionPlanBoolJSONTagsDoNotOmitFalse(t *testing.T) {
	typ := reflect.TypeOf(SubscriptionPlan{})

	forSale, ok := typ.FieldByName("ForSale")
	require.True(t, ok)
	require.Equal(t, "for_sale", forSale.Tag.Get("json"))

	resetEnabled, ok := typ.FieldByName("ResetEnabled")
	require.True(t, ok)
	require.Equal(t, "reset_enabled", resetEnabled.Tag.Get("json"))
}
