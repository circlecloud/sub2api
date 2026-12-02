package repository

import (
	"strings"

	entsql "entgo.io/ent/dialect/sql"
	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
)

// buildAccountExcelRuntimeOrder resolves inherited list-sort values before LIMIT
// and OFFSET. A scalar subquery cannot multiply rows or change the count query.
// Spark and ordinary accounts retain their own values and existing NULL order.
func buildAccountExcelRuntimeOrder(sortField, order string) (dbaccount.OrderOption, bool) {
	var column string
	switch sortField {
	case "last_used_at":
		column = dbaccount.FieldLastUsedAt
	case "upstream_billing_rate", "usage_7d_remaining":
	default:
		return nil, false
	}
	direction, nullOrder := "ASC", "NULLS LAST"
	if order == "desc" {
		direction = "DESC"
		// Preserve PostgreSQL's previous scalar DESC ordering, including ordinary
		// accounts with a NULL last_used_at. Derived values have always used LAST.
		if column != "" {
			nullOrder = "NULLS FIRST"
		}
	}
	return func(s *entsql.Selector) {
		parent := entsql.Dialect("postgres").Table(dbaccount.Table).As("excel_sort_parent")
		value := func(c func(string) string) string {
			switch sortField {
			case "upstream_billing_rate":
				return upstreamBillingRateSortExpression(c(dbaccount.FieldExtra))
			case "usage_7d_remaining":
				// Rebind only trusted identifiers in the existing expression; keep
				// numeric parsing and provider-specific utilization semantics shared.
				return strings.NewReplacer(
					`"accounts"."extra"`, c(dbaccount.FieldExtra),
					`"accounts"."platform"`, c(dbaccount.FieldPlatform),
					`"accounts"."type"`, c(dbaccount.FieldType),
				).Replace(accountUsage7dRemainingExpr())
			default:
				return c(column)
			}
		}
		// No COALESCE to the shadow's stored placeholders: a missing, deleted or
		// invalid parent produces SQL NULL, just like an unavailable runtime value.
		parentExpression := value(parent.C)
		if sortField == "usage_7d_remaining" {
			webExpression := strings.ReplaceAll(parentExpression, parent.C(dbaccount.FieldType), "'oauth'")
			parentExpression = "CASE WHEN " + parent.C(dbaccount.FieldType) + " = 'web' THEN " + webExpression + " ELSE " + parentExpression + " END"
		}
		parentValue := "(SELECT " + parentExpression +
			` FROM "accounts" AS "excel_sort_parent" WHERE ` + parent.C(dbaccount.FieldID) + " = " + s.C(dbaccount.FieldParentAccountID) +
			" AND " + parent.C(dbaccount.FieldDeletedAt) + " IS NULL" +
			" AND " + parent.C(dbaccount.FieldParentAccountID) + " IS NULL" +
			" AND " + parent.C(dbaccount.FieldPlatform) + " = 'openai'" +
			" AND " + parent.C(dbaccount.FieldType) + " IN ('oauth', 'web'))"
		expression := "CASE WHEN " + s.C(dbaccount.FieldUpstreamProtocol) + " = 'excel' AND " +
			s.C(dbaccount.FieldParentAccountID) + " > 0 THEN " + parentValue +
			" ELSE " + value(s.C) + " END"
		s.OrderExpr(entsql.Expr(expression + " " + direction + " " + nullOrder))
	}, true
}
