package service

import "github.com/Wei-Shaw/sub2api/internal/config"

func (s *OpenAIGatewayService) ResolveOpenAISchedulerBucket(groupID *int64) SchedulerBucket {
	return s.ResolveOpenAISchedulerBucketForCapability(groupID, "")
}

func (s *OpenAIGatewayService) ResolveOpenAISchedulerBucketForCapability(groupID *int64, capability AccountInterfaceCapability) SchedulerBucket {
	if s != nil && s.schedulerSnapshot != nil {
		if capability == "" {
			return s.schedulerSnapshot.bucketFor(groupID, PlatformOpenAI, SchedulerModeSingle)
		}
		return s.schedulerSnapshot.bucketForCapability(groupID, PlatformOpenAI, SchedulerModeSingle, capability)
	}

	normalizedGroupID := int64(0)
	if s == nil || s.cfg == nil || s.cfg.RunMode != config.RunModeSimple {
		if groupID != nil && *groupID > 0 {
			normalizedGroupID = *groupID
		}
	}

	return SchedulerBucket{
		GroupID:    normalizedGroupID,
		Platform:   PlatformOpenAI,
		Mode:       SchedulerModeSingle,
		Capability: capability,
	}
}

func (s *OpenAIGatewayService) ResolveOpenAISchedulerBucketString(groupID *int64) string {
	return s.ResolveOpenAISchedulerBucketStringForCapability(groupID, "")
}

func (s *OpenAIGatewayService) ResolveOpenAISchedulerBucketStringForCapability(groupID *int64, capability AccountInterfaceCapability) string {
	return s.ResolveOpenAISchedulerBucketForCapability(groupID, capability).String()
}
