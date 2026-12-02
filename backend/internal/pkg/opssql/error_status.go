// Package opssql shares operations SQL expressions across collectors and repositories.
package opssql

import "strings"

// ErrorEffectiveStatusExpr prefers explicit upstream status, then the final
// upstream event, then client status. alias must be a trusted SQL identifier.
func ErrorEffectiveStatusExpr(alias string) string {
	alias = strings.TrimSpace(alias)
	if alias == "" {
		alias = "e"
	}
	return "COALESCE(NULLIF(" + alias + ".upstream_status_code, 0), " + ErrorLastUpstreamEventStatusExpr(alias) + ", NULLIF(" + alias + ".status_code, 0), 0)"
}

// ErrorLastUpstreamEventStatusExpr reads only the final event, never an earlier
// retry. alias must be a trusted SQL identifier.
func ErrorLastUpstreamEventStatusExpr(alias string) string {
	return "(SELECT CASE WHEN COALESCE(ev.item->>'upstream_status_code', ev.item->>'status_code', '') ~ '^[0-9]+$' THEN COALESCE(ev.item->>'upstream_status_code', ev.item->>'status_code')::INT ELSE NULL END FROM jsonb_array_elements(COALESCE(NULLIF(" + alias + ".upstream_errors, 'null'::jsonb), '[]'::jsonb)) WITH ORDINALITY AS ev(item, ord) ORDER BY ev.ord DESC LIMIT 1)"
}
