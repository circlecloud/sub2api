package i18nresources

import "embed"

// FS contains API-facing localization resources.
//
//go:embed *.yaml
var FS embed.FS
