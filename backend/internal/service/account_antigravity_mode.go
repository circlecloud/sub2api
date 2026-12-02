package service

import (
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const (
	AntigravityRequestModeExtraKey = "antigravity_request_mode"
	AntigravityRequestModeDefault  = "default"
	AntigravityRequestModeIDE      = "ide"
)

// ParseAntigravityRequestMode validates the API and persisted mode without changing extra replacement semantics.
func ParseAntigravityRequestMode(mode string) (string, error) {
	switch mode {
	case "", AntigravityRequestModeDefault:
		return AntigravityRequestModeDefault, nil
	case AntigravityRequestModeIDE:
		return mode, nil
	default:
		return "", infraerrors.BadRequest("ANTIGRAVITY_REQUEST_MODE_INVALID", "antigravity_request_mode must be default or ide")
	}
}

func ValidateAntigravityRequestMode(platform, accountType string, extra map[string]any) error {
	value, exists := extra[AntigravityRequestModeExtraKey]
	if !exists || value == nil {
		return nil
	}
	raw, ok := value.(string)
	if !ok {
		return infraerrors.BadRequest("ANTIGRAVITY_REQUEST_MODE_INVALID", "antigravity_request_mode must be a string")
	}
	mode, err := ParseAntigravityRequestMode(raw)
	if err != nil {
		return err
	}
	if mode == AntigravityRequestModeIDE && (platform != PlatformAntigravity || accountType != AccountTypeOAuth) {
		return infraerrors.BadRequest("ANTIGRAVITY_REQUEST_MODE_UNSUPPORTED", "IDE request mode requires an Antigravity OAuth account")
	}
	return nil
}

func (a *Account) AntigravityRequestMode() string {
	if a == nil {
		return AntigravityRequestModeDefault
	}
	mode, _ := a.Extra[AntigravityRequestModeExtraKey].(string)
	if mode == "" {
		return AntigravityRequestModeDefault
	}
	return mode
}

// AntigravityConfiguredProjectID reads saved project configuration without discovery.
func (a *Account) AntigravityConfiguredProjectID() string {
	return antigravityIDEConfiguredProjectID(a)
}

func (a *Account) UsesAntigravityIDE() bool {
	return a != nil && a.Platform == PlatformAntigravity && a.Type == AccountTypeOAuth && a.AntigravityRequestMode() == AntigravityRequestModeIDE
}
