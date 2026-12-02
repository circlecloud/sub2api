//go:build slow

package service

import "testing"

func TestSlowSeedreamKeepaliveCoversResultDownload(t *testing.T) {
	testSeedreamResultDownload(t, true)
}
