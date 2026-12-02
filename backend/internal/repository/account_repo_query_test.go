package repository

import (
	"testing"

	entsql "entgo.io/ent/dialect/sql"
	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

func TestAccountListOrder_Usage7dRemainingAscUsesSnapshotOrder(t *testing.T) {
	selector := entsql.Dialect("postgres").Select("*").From(entsql.Table(dbaccount.Table))

	for _, option := range accountListOrder(pagination.PaginationParams{SortBy: "usage_7d_remaining", SortOrder: "asc"}) {
		option(selector)
	}

	query, args := selector.Query()
	require.Empty(t, args)
	require.Contains(t, query, `ELSE CASE WHEN "accounts"."platform" = 'openai' AND "accounts"."type" = 'oauth'`)
	require.Contains(t, query, `"accounts"."extra"->>'codex_7d_used_percent'`)
	require.Contains(t, query, `"accounts"."extra"->>'passive_usage_7d_utilization'`)
	require.Contains(t, query, `NULLS LAST, "accounts"."id" DESC`)
}

func TestAccountListOrder_Usage7dRemainingDescUsesSnapshotOrder(t *testing.T) {
	selector := entsql.Dialect("postgres").Select("*").From(entsql.Table(dbaccount.Table))

	for _, option := range accountListOrder(pagination.PaginationParams{SortBy: "usage_7d_remaining", SortOrder: "desc"}) {
		option(selector)
	}

	query, args := selector.Query()
	require.Empty(t, args)
	require.Contains(t, query, `ELSE CASE WHEN "accounts"."platform" = 'openai' AND "accounts"."type" = 'oauth'`)
	require.Contains(t, query, `DESC NULLS LAST, "accounts"."id" DESC`)
}
