package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSchedulerBucketString_IncludesCapabilityWhenPresent(t *testing.T) {
	legacy := SchedulerBucket{GroupID: 42, Platform: PlatformOpenAI, Mode: SchedulerModeSingle}
	require.Equal(t, "42:openai:single", legacy.String())

	bucket := SchedulerBucket{GroupID: 42, Platform: PlatformOpenAI, Mode: SchedulerModeSingle, Capability: AccountInterfaceCapabilityOpenAIImages}
	require.Equal(t, "42:openai:single:openai_images", bucket.String())
}

func TestParseSchedulerBucket_AcceptsLegacyThreePartBucket(t *testing.T) {
	bucket, ok := ParseSchedulerBucket("42:openai:single")
	require.True(t, ok)
	require.Equal(t, SchedulerBucket{GroupID: 42, Platform: PlatformOpenAI, Mode: SchedulerModeSingle}, bucket)
}

func TestParseSchedulerBucket_AcceptsCapabilityBucket(t *testing.T) {
	bucket, ok := ParseSchedulerBucket("42:openai:single:openai_images")
	require.True(t, ok)
	require.Equal(t, SchedulerBucket{
		GroupID:    42,
		Platform:   PlatformOpenAI,
		Mode:       SchedulerModeSingle,
		Capability: AccountInterfaceCapabilityOpenAIImages,
	}, bucket)
}

func TestParseSchedulerBucket_RejectsInvalidCapabilityBuckets(t *testing.T) {
	_, ok := ParseSchedulerBucket("42:openai:single:")
	require.False(t, ok)

	_, ok = ParseSchedulerBucket("42:openai:single:openai_images:extra")
	require.False(t, ok)
}
