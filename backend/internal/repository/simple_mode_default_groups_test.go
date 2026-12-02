package repository

import (
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestSimpleModeDefaultGroupRequirementsIncludeKiro(t *testing.T) {
	required := simpleModeDefaultGroupRequirements()

	require.Equal(t, 1, required[service.PlatformKiro])
}
