package service

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

func deriveKiroOAuthMachineID(refreshToken string) string {
	refreshToken = strings.TrimSpace(refreshToken)
	if refreshToken == "" {
		return ""
	}
	return kiroMachineIDHash("KotlinNativeAPI/" + refreshToken)
}

func normalizeOrDeriveKiroOAuthMachineID(machineID, refreshToken string) string {
	if normalized := normalizeKiroMachineID(machineID); normalized != "" {
		return normalized
	}
	return deriveKiroOAuthMachineID(refreshToken)
}

func resolveKiroMachineID(account *Account) string {
	if account == nil {
		return kiroMachineIDHash("KiroFallback/<nil>")
	}
	if normalized := normalizeKiroMachineID(account.GetCredential("machine_id")); normalized != "" {
		return normalized
	}
	if account.Type == AccountTypeAPIKey || strings.EqualFold(account.GetCredential("auth_method"), "api_key") || strings.EqualFold(account.GetCredential("auth_method"), "apikey") {
		if apiKey := strings.TrimSpace(firstNonEmpty(account.GetCredential("api_key"), account.GetCredential("kiro_api_key"), account.GetCredential("kiroApiKey"))); apiKey != "" {
			return kiroMachineIDHash("KiroAPIKey/" + apiKey)
		}
	} else if refreshToken := strings.TrimSpace(account.GetCredential("refresh_token")); refreshToken != "" {
		return kiroMachineIDHash("KotlinNativeAPI/" + refreshToken)
	}
	return kiroMachineIDHash(fmt.Sprintf("KiroFallback/%d", account.ID))
}

func normalizeKiroMachineID(machineID string) string {
	trimmed := strings.TrimSpace(machineID)
	if trimmed == "" {
		return ""
	}
	if len(trimmed) == 64 && isKiroHex(trimmed) {
		return strings.ToLower(trimmed)
	}
	if isCanonicalKiroUUID(trimmed) {
		withoutDashes := strings.ReplaceAll(trimmed, "-", "")
		withoutDashes = strings.ToLower(withoutDashes)
		return withoutDashes + withoutDashes
	}
	return ""
}

func isCanonicalKiroUUID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for i, r := range value {
		switch i {
		case 8, 13, 18, 23:
			if r != '-' {
				return false
			}
		default:
			if !isKiroHexRune(r) {
				return false
			}
		}
	}
	return true
}

func isKiroHex(value string) bool {
	for _, r := range value {
		if !isKiroHexRune(r) {
			return false
		}
	}
	return true
}

func isKiroHexRune(r rune) bool {
	return (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')
}

func kiroMachineIDHash(input string) string {
	sum := sha256.Sum256([]byte(input))
	return hex.EncodeToString(sum[:])
}
