package service

import "strings"

func mergeCookieHeaders(base, extra string) string {
	base = strings.TrimSpace(base)
	extra = strings.TrimSpace(extra)
	switch {
	case base == "":
		return extra
	case extra == "":
		return base
	default:
		return strings.TrimRight(base, "; ") + "; " + strings.TrimLeft(extra, "; ")
	}
}
