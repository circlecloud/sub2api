package repository

import (
	"strings"
	"testing"

	entsql "entgo.io/ent/dialect/sql"
	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

func TestAccountExcelRuntimeSortBeforePagination(t *testing.T) {
	for _, field := range []string{"last_used_at", "upstream_billing_rate", "usage_7d_remaining"} {
		for _, direction := range []string{"asc", "desc"} {
			for _, multi := range []bool{false, true} {
				name := field + "/" + direction
				if multi {
					name += "/multi"
				}
				t.Run(name, func(t *testing.T) {
					sortBy, sortOrder := field, direction
					if multi {
						sortBy += ",id"
						sortOrder += ",asc"
					}
					s := entsql.Dialect("postgres").Select("*").From(entsql.Table(dbaccount.Table)).Limit(2).Offset(2)
					for _, option := range accountListOrder(pagination.PaginationParams{SortBy: sortBy, SortOrder: sortOrder}) {
						option(s)
					}
					query, _ := s.Query()
					require.Contains(t, query, `ORDER BY CASE WHEN "accounts"."upstream_protocol" = 'excel' AND "accounts"."parent_account_id" > 0 THEN (SELECT `)
					require.Contains(t, query, `FROM "accounts" AS "excel_sort_parent" WHERE "excel_sort_parent"."id" = "accounts"."parent_account_id"`)
					// Invalid/missing parents yield scalar-subquery NULL, never a stale
					// shadow value. Ordinary/Spark values remain in the ELSE branch.
					require.Contains(t, query, `"excel_sort_parent"."deleted_at" IS NULL`)
					require.Contains(t, query, `"excel_sort_parent"."parent_account_id" IS NULL`)
					require.Contains(t, query, `"excel_sort_parent"."platform" = 'openai'`)
					require.Contains(t, query, `"excel_sort_parent"."type" IN ('oauth', 'web')) ELSE `)
					require.NotContains(t, query, "COALESCE((SELECT")
					require.NotContains(t, query, "JOIN")
					require.NotContains(t, query, "`", "PostgreSQL identifiers must remain quoted correctly")
					switch field {
					case "upstream_billing_rate":
						require.Contains(t, query, `"excel_sort_parent"."extra" #>> '{upstream_billing_probe,status}'`)
						require.Contains(t, query, `"accounts"."extra" #>> '{upstream_billing_probe,status}'`)
					case "usage_7d_remaining":
						require.Contains(t, query, `"excel_sort_parent"."extra"->>'codex_7d_used_percent'`)
						require.NotContains(t, query, "openai_oauth_codex_")
						require.Contains(t, query, `CASE WHEN "excel_sort_parent"."type" = 'web' THEN`)
						require.Contains(t, query, `"accounts"."extra"->>'passive_usage_7d_utilization'`)
					default:
						require.Contains(t, query, `THEN (SELECT "excel_sort_parent"."`+field+`"`)
						require.Contains(t, query, ` ELSE "accounts"."`+field+`" END`)
					}
					nulls, tie := "NULLS LAST", strings.ToUpper(direction)
					if direction == "desc" && field != "upstream_billing_rate" && field != "usage_7d_remaining" {
						nulls = "NULLS FIRST"
					}
					if multi {
						tie = "ASC"
					} else if field == "usage_7d_remaining" {
						tie = "DESC"
					}
					require.Contains(t, query, "END "+strings.ToUpper(direction)+" "+nulls+`, "accounts"."id" `+tie+" LIMIT 2 OFFSET 2")
				})
			}
		}
	}
}

func TestAccountExcelRuntimeSortAliasesAndStableTie(t *testing.T) {
	s := entsql.Dialect("postgres").Select("*").From(entsql.Table(dbaccount.Table).As("route")).Limit(1).Offset(1)
	for _, option := range accountListOrder(pagination.PaginationParams{SortBy: "usage_7d_remaining,priority,priority", SortOrder: "desc,asc,desc"}) {
		option(s)
	}
	query, _ := s.Query()
	require.Contains(t, query, `"excel_sort_parent"."id" = "route"."parent_account_id"`)
	require.Contains(t, query, `"route"."extra"->>'codex_7d_used_percent'`)
	require.NotContains(t, query, `"accounts"."extra"`)
	require.Equal(t, 1, strings.Count(query, ` AS "excel_sort_parent"`))
	require.Contains(t, query, `"route"."priority" ASC, "route"."id" DESC LIMIT 1 OFFSET 1`)
}

func TestAccountExcelRuntimeSortKeepsIdentityFieldsLocal(t *testing.T) {
	for _, field := range []string{"rate_multiplier", "priority", "id", "name", "status", "schedulable", "expires_at", "created_at"} {
		s := entsql.Dialect("postgres").Select("*").From(entsql.Table(dbaccount.Table))
		for _, option := range accountListOrder(pagination.PaginationParams{SortBy: field, SortOrder: "asc"}) {
			option(s)
		}
		query, _ := s.Query()
		require.NotContains(t, query, "excel_sort_parent")
		require.Contains(t, query, `ORDER BY "accounts"."`+field+`" ASC`)
	}
}

func TestAccountExcelRuntimeSortRejectsUntrustedIdentifiers(t *testing.T) {
	payload := "priority); DROP TABLE accounts; --"
	_, ok := buildAccountExcelRuntimeOrder(payload, "asc")
	require.False(t, ok)
	for _, sortBy := range []string{payload, "priority," + payload + ",priority"} {
		s := entsql.Dialect("postgres").Select("*").From(entsql.Table(dbaccount.Table))
		for _, option := range accountListOrder(pagination.PaginationParams{SortBy: sortBy, SortOrder: "desc); SELECT 1; --"}) {
			option(s)
		}
		query, _ := s.Query()
		require.NotContains(t, query, "DROP")
		require.NotContains(t, query, "SELECT 1")
		require.LessOrEqual(t, strings.Count(query, " AS \"excel_sort_parent\""), 1)
	}
}
