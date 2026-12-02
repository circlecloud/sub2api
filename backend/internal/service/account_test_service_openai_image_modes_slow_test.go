//go:build slow

package service

import "testing"

func TestSlowAccountTestImageTierDispatch(t *testing.T) {
	for _, downstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		for _, upstream := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
			runAccountTestImageTierDispatch(t, downstream, upstream, true)
		}
	}
}
