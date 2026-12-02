package repository

import (
	"database/sql/driver"
	"strconv"
	"strings"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestOpenAIPlanTypePredicateUsesEffectivePlanPrecedenceAndParentFallback(t *testing.T) {
	selector := entsql.Dialect(dialect.Postgres).Select().From(entsql.Table(dbaccount.Table))
	predicates, err := buildAccountFilterPredicates(service.AccountListFilters{OpenAIPlanType: "prolite"})
	require.NoError(t, err)
	for _, predicate := range predicates {
		predicate(selector)
	}

	query, args := selector.Query()

	require.Contains(t, query, `"accounts"."platform" = $1`)
	require.Contains(t, query, `"accounts"."type" = $2`)
	require.Contains(t, query, `COALESCE(CASE WHEN jsonb_typeof("accounts"."credentials"->'plan_type') = 'string' THEN NULLIF(LOWER(TRIM("accounts"."credentials"->>'plan_type')), '') END`)
	require.Contains(t, query, `CASE WHEN jsonb_typeof("accounts"."credentials"->'chatgpt_plan_type') = 'string' THEN NULLIF(LOWER(TRIM("accounts"."credentials"->>'chatgpt_plan_type')), '') END`)
	require.Contains(t, query, `SELECT COALESCE(CASE WHEN jsonb_typeof(parent."credentials"->'plan_type') = 'string' THEN NULLIF(LOWER(TRIM(parent."credentials"->>'plan_type')), '') END, CASE WHEN jsonb_typeof(parent."credentials"->'chatgpt_plan_type') = 'string' THEN NULLIF(LOWER(TRIM(parent."credentials"->>'chatgpt_plan_type')), '') END) FROM "accounts" AS parent`)
	require.Contains(t, query, `parent."id" = "accounts"."parent_account_id"`)
	require.Contains(t, query, `IN ($3, $4)`)
	require.Equal(t, []any{service.PlatformOpenAI, service.AccountTypeOAuth, "prolite", "chatgptprolite"}, args)
}

func TestExactAccountGroupSetPredicateUsesSubquery(t *testing.T) {
	selector := entsql.Dialect(dialect.Postgres).Select().From(entsql.Table(dbaccount.Table))

	exactAccountGroupSetPredicate([]int64{42, 42, 0, -1, 7})(selector)
	query, args := selector.Query()

	require.Contains(t, query, `FROM "accounts" WHERE "accounts"."id" IN (SELECT`)
	require.Contains(t, query, `FROM "account_groups"`)
	require.Contains(t, query, `GROUP BY "account_groups"."account_id"`)
	require.Contains(t, query, `COUNT(CASE WHEN group_id = ANY($2) THEN 1 END) = $3`)
	require.Len(t, args, 3)
	require.Equal(t, 2, args[0])
	require.Equal(t, 2, args[2])
}

func TestAccountGroupFiltersUseSinglePostgresArrayArgument(t *testing.T) {
	const groupCount = 65536
	parts := make([]string, groupCount)
	for index := range parts {
		parts[index] = strconv.Itoa(index + 1)
	}
	groupFilter := strings.Join(parts, ",")

	for _, testCase := range []struct {
		name    string
		filters service.AccountListFilters
		negated bool
	}{
		{name: "include", filters: service.AccountListFilters{GroupIDs: groupFilter}},
		{name: "exclude", filters: service.AccountListFilters{GroupExcludeIDs: groupFilter}, negated: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			query, args := accountFilterSQL(t, dialect.Postgres, testCase.filters)

			require.Contains(t, query, `"account_groups"."group_id" = ANY($1)`)
			if testCase.negated {
				require.Contains(t, query, `NOT (EXISTS`)
			} else {
				require.NotContains(t, query, `NOT (EXISTS`)
			}
			require.Len(t, args, 1)
			arrayArg, ok := args[0].(driver.Valuer)
			require.True(t, ok, "PostgreSQL group filter argument must be an array valuer")
			value, err := arrayArg.Value()
			require.NoError(t, err)
			require.Equal(t, "{1,2,3,4,5", value.(string)[:10])
		})
	}
}

func TestAccountGroupFiltersKeepINArgumentsForNonPostgresDialects(t *testing.T) {
	for _, testCase := range []struct {
		name    string
		filters service.AccountListFilters
	}{
		{name: "include", filters: service.AccountListFilters{GroupIDs: "7,11,42"}},
		{name: "exclude", filters: service.AccountListFilters{GroupExcludeIDs: "7,11,42"}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			query, args := accountFilterSQL(t, dialect.SQLite, testCase.filters)

			require.Contains(t, query, "`account_groups`.`group_id` IN (?, ?, ?)")
			require.NotContains(t, query, "ANY(")
			require.Equal(t, []any{int64(7), int64(11), int64(42)}, args)
		})
	}
}

func accountFilterSQL(t *testing.T, dialectName string, filters service.AccountListFilters) (string, []any) {
	t.Helper()
	selector := entsql.Dialect(dialectName).Select().From(entsql.Table(dbaccount.Table))
	predicates, err := buildAccountFilterPredicates(filters)
	require.NoError(t, err)
	for _, predicate := range predicates {
		predicate(selector)
	}
	return selector.Query()
}
