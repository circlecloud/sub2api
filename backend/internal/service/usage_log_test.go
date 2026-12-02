package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseUsageBillingSource(t *testing.T) {
	for _, tc := range []struct {
		name, billing, group string
		wantType             *int8
		wantGroup            int64
		wantError            bool
	}{
		{name: "all"},
		{name: "balance", billing: "0", wantType: func() *int8 { v := int8(0); return &v }()},
		{name: "legacy subscriptions", billing: "1", wantType: func() *int8 { v := int8(1); return &v }()},
		{name: "implicit subscription", group: "42", wantType: func() *int8 { v := int8(1); return &v }(), wantGroup: 42},
		{name: "subscription group", billing: "1", group: "42", wantType: func() *int8 { v := int8(1); return &v }(), wantGroup: 42},
		{name: "conflict", billing: "0", group: "42", wantError: true},
		{name: "zero", group: "0", wantError: true},
		{name: "negative", group: "-1", wantError: true},
		{name: "invalid", group: "oops", wantError: true},
		{name: "overflow", group: "9223372036854775808", wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bt, group, err := ParseUsageBillingSource(tc.billing, tc.group)
			if tc.wantError {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantType, bt)
			require.Equal(t, tc.wantGroup, group)
		})
	}
}

func TestParseUsageGroupSource(t *testing.T) {
	source, err := ParseUsageGroupSource("", false)
	require.NoError(t, err)
	require.Equal(t, "request", source)
	for _, source := range []string{"request", "billing"} {
		parsed, err := ParseUsageGroupSource(source, true)
		require.NoError(t, err)
		require.Equal(t, source, parsed)
	}
	for _, raw := range []string{"", "unknown", "REQUEST", "billing OR 1=1"} {
		_, err := ParseUsageGroupSource(raw, true)
		require.Error(t, err)
	}
}

func TestParseUsageGroupDimensionID(t *testing.T) {
	id, err := ParseUsageGroupDimensionID("", false)
	require.NoError(t, err)
	require.Nil(t, id)
	for raw, expected := range map[string]int64{"0": 0, "17": 17} {
		id, err := ParseUsageGroupDimensionID(raw, true)
		require.NoError(t, err)
		require.NotNil(t, id)
		require.Equal(t, expected, *id)
	}
	for _, raw := range []string{"", "-1", "1.5", "abc", "9223372036854775808"} {
		_, err := ParseUsageGroupDimensionID(raw, true)
		require.Error(t, err)
	}
}

func TestParseUsageRequestType(t *testing.T) {
	t.Parallel()

	type testCase struct {
		name    string
		input   string
		want    RequestType
		wantErr bool
	}

	cases := []testCase{
		{name: "unknown", input: "unknown", want: RequestTypeUnknown},
		{name: "sync", input: "sync", want: RequestTypeSync},
		{name: "stream", input: "stream", want: RequestTypeStream},
		{name: "ws_v2", input: "ws_v2", want: RequestTypeWSV2},
		{name: "case_insensitive", input: "WS_V2", want: RequestTypeWSV2},
		{name: "trim_spaces", input: "  stream  ", want: RequestTypeStream},
		{name: "invalid", input: "xxx", wantErr: true},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := ParseUsageRequestType(tc.input)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestRequestTypeNormalizeAndString(t *testing.T) {
	t.Parallel()

	require.Equal(t, RequestTypeUnknown, RequestType(99).Normalize())
	require.Equal(t, "unknown", RequestType(99).String())
	require.Equal(t, "sync", RequestTypeSync.String())
	require.Equal(t, "stream", RequestTypeStream.String())
	require.Equal(t, "ws_v2", RequestTypeWSV2.String())
}

func TestRequestTypeFromLegacy(t *testing.T) {
	t.Parallel()

	require.Equal(t, RequestTypeWSV2, RequestTypeFromLegacy(false, true))
	require.Equal(t, RequestTypeStream, RequestTypeFromLegacy(true, false))
	require.Equal(t, RequestTypeSync, RequestTypeFromLegacy(false, false))
}

func TestApplyLegacyRequestFields(t *testing.T) {
	t.Parallel()

	stream, ws := ApplyLegacyRequestFields(RequestTypeSync, true, true)
	require.False(t, stream)
	require.False(t, ws)

	stream, ws = ApplyLegacyRequestFields(RequestTypeStream, false, true)
	require.True(t, stream)
	require.False(t, ws)

	stream, ws = ApplyLegacyRequestFields(RequestTypeWSV2, false, false)
	require.True(t, stream)
	require.True(t, ws)

	stream, ws = ApplyLegacyRequestFields(RequestTypeUnknown, true, false)
	require.True(t, stream)
	require.False(t, ws)
}

func TestUsageLogSyncRequestTypeAndLegacyFields(t *testing.T) {
	t.Parallel()

	log := &UsageLog{RequestType: RequestTypeWSV2, Stream: false, OpenAIWSMode: false}
	log.SyncRequestTypeAndLegacyFields()

	require.Equal(t, RequestTypeWSV2, log.RequestType)
	require.True(t, log.Stream)
	require.True(t, log.OpenAIWSMode)
}

func TestUsageLogEffectiveRequestTypeFallback(t *testing.T) {
	t.Parallel()

	log := &UsageLog{RequestType: RequestTypeUnknown, Stream: true, OpenAIWSMode: true}
	require.Equal(t, RequestTypeWSV2, log.EffectiveRequestType())
}

func TestUsageLogEffectiveRequestTypeNilReceiver(t *testing.T) {
	t.Parallel()

	var log *UsageLog
	require.Equal(t, RequestTypeUnknown, log.EffectiveRequestType())
}

func TestUsageLogSyncRequestTypeAndLegacyFieldsNilReceiver(t *testing.T) {
	t.Parallel()

	var log *UsageLog
	log.SyncRequestTypeAndLegacyFields()
}
