package repository

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	dbaccountgroup "github.com/Wei-Shaw/sub2api/ent/accountgroup"
	dbpredicate "github.com/Wei-Shaw/sub2api/ent/predicate"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"

	entdialect "entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"entgo.io/ent/dialect/sql/sqljson"
)

func parseBulkAccountSearchFilter(raw string) (string, *int64) {
	search := strings.TrimSpace(raw)
	if search == "" {
		return "", nil
	}
	if strings.HasPrefix(search, "#") {
		idPart := strings.TrimSpace(search[1:])
		id, err := strconv.ParseInt(idPart, 10, 64)
		if err == nil && id > 0 {
			return "", &id
		}
	}
	return search, nil
}

func jsonStringValueExpression(dialectName, jsonColumn, key string) string {
	var stringTypePredicate string
	if dialectName == entdialect.Postgres {
		stringTypePredicate = fmt.Sprintf("jsonb_typeof(%s->'%s') = 'string'", jsonColumn, key)
	} else {
		stringTypePredicate = fmt.Sprintf("json_type(%s, '$.%s') = 'text'", jsonColumn, key)
	}
	return fmt.Sprintf(
		"CASE WHEN %s THEN NULLIF(LOWER(TRIM(%s->>'%s')), '') END",
		stringTypePredicate,
		jsonColumn,
		key,
	)
}

func buildOpenAIPlanTypePredicate(planType string) dbpredicate.Account {
	normalized := strings.ToLower(strings.TrimSpace(planType))
	if normalized == "chatgptpro" {
		normalized = "pro"
	} else if normalized == "chatgptprolite" {
		normalized = "prolite"
	}

	return dbpredicate.Account(func(s *entsql.Selector) {
		credentialsColumn := s.C(dbaccount.FieldCredentials)
		parentAccountIDColumn := s.C(dbaccount.FieldParentAccountID)
		planTypeExpression := jsonStringValueExpression(s.Dialect(), credentialsColumn, "plan_type")
		chatGPTPlanTypeExpression := jsonStringValueExpression(s.Dialect(), credentialsColumn, "chatgpt_plan_type")
		parentPlanTypeExpression := jsonStringValueExpression(s.Dialect(), `parent."credentials"`, "plan_type")
		parentChatGPTPlanTypeExpression := jsonStringValueExpression(s.Dialect(), `parent."credentials"`, "chatgpt_plan_type")
		parentPlan := fmt.Sprintf(`SELECT COALESCE(%s, %s) FROM "accounts" AS parent WHERE parent."id" = %s`,
			parentPlanTypeExpression, parentChatGPTPlanTypeExpression, parentAccountIDColumn)
		localPlan := fmt.Sprintf(`COALESCE(%s, %s, (%s))`, planTypeExpression, chatGPTPlanTypeExpression, parentPlan)

		plans := []any{normalized}
		if normalized == "pro" {
			plans = append(plans, "chatgptpro")
		} else if normalized == "prolite" {
			plans = append(plans, "chatgptprolite")
		}
		s.Where(entsql.P(func(b *entsql.Builder) {
			b.WriteString("(CASE WHEN ").Join(openAISiwcShadowCondition(s)).WriteString(" THEN (").WriteString(parentPlan).
				WriteString(` AND parent."deleted_at" IS NULL AND parent."parent_account_id" IS NULL AND parent."platform" = 'openai' AND parent."type" IN ('oauth', 'web')) ELSE `).
				WriteString(localPlan).WriteString(" END)")
			if len(plans) == 1 {
				b.WriteString(" = ").Arg(plans[0])
				return
			}
			b.WriteString(" IN (").Args(plans...).WriteByte(')')
		}))
	})
}

func buildAccountPrivacyModePredicate(privacyMode string) dbpredicate.Account {
	return func(s *entsql.Selector) {
		privacyMatches := func(extraColumn string) *entsql.Predicate {
			path := sqljson.Path("privacy_mode")
			if privacyMode == service.AccountPrivacyModeUnsetFilter {
				return entsql.Or(entsql.Not(sqljson.HasKey(extraColumn, path)), sqljson.ValueIsNull(extraColumn, path), sqljson.ValueEQ(extraColumn, "", path))
			}
			return sqljson.ValueEQ(extraColumn, privacyMode, path)
		}
		parent := entsql.Table(dbaccount.Table).As("privacy_parent")
		parentQuery := entsql.Dialect(s.Dialect()).Select(parent.C(dbaccount.FieldID)).From(parent).
			Where(entsql.And(
				entsql.ColumnsEQ(parent.C(dbaccount.FieldID), s.C(dbaccount.FieldParentAccountID)),
				entsql.IsNull(parent.C(dbaccount.FieldDeletedAt)),
				entsql.IsNull(parent.C(dbaccount.FieldParentAccountID)),
				entsql.EQ(parent.C(dbaccount.FieldPlatform), service.PlatformOpenAI),
				entsql.In(parent.C(dbaccount.FieldType), service.AccountTypeOAuth, service.AccountTypeWeb),
				privacyMatches(parent.C(dbaccount.FieldExtra)),
			))
		siwcShadow := openAISiwcShadowCondition(s)
		s.Where(entsql.Or(
			entsql.And(siwcShadow, entsql.Exists(parentQuery)),
			entsql.And(entsql.Not(siwcShadow), privacyMatches(s.C(dbaccount.FieldExtra))),
		))
	}
}

// buildAccountRefreshTokenPredicate checks the credential owner in the same SQL
// query. Shadows never fall back to residual credentials on their own row.
func buildAccountRefreshTokenPredicate(hasToken bool) dbpredicate.Account {
	return func(s *entsql.Selector) {
		tokenPresent := func(column string) *entsql.Predicate {
			path := sqljson.Path("refresh_token")
			return entsql.And(sqljson.HasKey(column, path), sqljson.ValueIsNotNull(column, path), entsql.Not(sqljson.ValueEQ(column, "", path)))
		}
		parent := entsql.Table(dbaccount.Table).As("credential_parent")
		parentQuery := entsql.Dialect(s.Dialect()).Select(parent.C(dbaccount.FieldID)).From(parent).
			Where(entsql.And(
				entsql.ColumnsEQ(parent.C(dbaccount.FieldID), s.C(dbaccount.FieldParentAccountID)),
				entsql.IsNull(parent.C(dbaccount.FieldDeletedAt)),
				entsql.IsNull(parent.C(dbaccount.FieldParentAccountID)),
				entsql.EQ(parent.C(dbaccount.FieldPlatform), service.PlatformOpenAI),
				entsql.Or(
					entsql.EQ(parent.C(dbaccount.FieldType), service.AccountTypeOAuth),
					entsql.And(
						entsql.EQ(s.C(dbaccount.FieldUpstreamProtocol), dbaccount.UpstreamProtocolExcel),
						entsql.EQ(parent.C(dbaccount.FieldType), service.AccountTypeWeb),
					),
				),
				tokenPresent(parent.C(dbaccount.FieldCredentials)),
			))
		sharedToken := entsql.And(
			entsql.EQ(s.C(dbaccount.FieldPlatform), service.PlatformOpenAI),
			entsql.EQ(s.C(dbaccount.FieldType), service.AccountTypeOAuth),
			entsql.Or(
				entsql.And(
					entsql.EQ(s.C(dbaccount.FieldUpstreamProtocol), dbaccount.UpstreamProtocolExcel),
					entsql.EQ(s.C(dbaccount.FieldQuotaDimension), dbaccount.QuotaDimensionGlobal),
				),
				entsql.And(
					entsql.EQ(s.C(dbaccount.FieldUpstreamProtocol), dbaccount.UpstreamProtocolDefault),
					entsql.EQ(s.C(dbaccount.FieldQuotaDimension), dbaccount.QuotaDimensionSpark),
				),
			),
			entsql.Exists(parentQuery),
		)
		localToken := tokenPresent(s.C(dbaccount.FieldCredentials))
		if !hasToken {
			sharedToken = entsql.Not(sharedToken)
			path := sqljson.Path("refresh_token")
			localToken = entsql.Or(
				entsql.Not(sqljson.HasKey(s.C(dbaccount.FieldCredentials), path)),
				sqljson.ValueIsNull(s.C(dbaccount.FieldCredentials), path),
				sqljson.ValueEQ(s.C(dbaccount.FieldCredentials), "", path),
			)
		}
		siwcShadow := openAISiwcShadowCondition(s)
		s.Where(entsql.Or(
			entsql.And(entsql.Or(entsql.IsNull(s.C(dbaccount.FieldParentAccountID)), siwcShadow), localToken),
			entsql.And(entsql.NotNull(s.C(dbaccount.FieldParentAccountID)), entsql.Not(siwcShadow), sharedToken),
		))
	}
}

func accountGroupIDInPredicate(groupIDs []int64) dbpredicate.AccountGroup {
	return dbpredicate.AccountGroup(func(s *entsql.Selector) {
		if s.Dialect() != entdialect.Postgres {
			dbaccountgroup.GroupIDIn(groupIDs...)(s)
			return
		}
		s.Where(entsql.P(func(b *entsql.Builder) {
			b.Ident(s.C(dbaccountgroup.FieldGroupID)).
				WriteString(" = ANY(").
				Arg(pq.Array(groupIDs)).
				WriteByte(')')
		}))
	})
}

func buildAccountFilterPredicates(filters service.AccountListFilters) ([]dbpredicate.Account, error) {
	predicates := make([]dbpredicate.Account, 0, 8)

	shadowType, err := service.ParseAccountShadowTypeFilter(filters.ShadowType)
	if err != nil {
		return nil, err
	}
	switch shadowType {
	case "none":
		predicates = append(predicates, dbaccount.ParentAccountIDIsNil())
	case "all":
		predicates = append(predicates, dbaccount.ParentAccountIDNotNil())
	case "spark":
		predicates = append(predicates,
			dbaccount.ParentAccountIDNotNil(),
			dbaccount.QuotaDimensionEQ(dbaccount.QuotaDimensionSpark),
			dbaccount.UpstreamProtocolEQ(dbaccount.UpstreamProtocolDefault),
		)
	case "excel":
		predicates = append(predicates,
			dbaccount.ParentAccountIDNotNil(),
			dbaccount.UpstreamProtocolEQ(dbaccount.UpstreamProtocolExcel),
		)
	case service.UpstreamProtocolSIWC:
		predicates = append(predicates, openAISiwcShadowPredicate)
	}

	if platform := strings.TrimSpace(filters.Platform); platform != "" {
		predicates = append(predicates, dbaccount.PlatformEQ(platform))
	}
	if accountType := strings.TrimSpace(filters.AccountType); accountType != "" {
		predicates = append(predicates, dbaccount.TypeEQ(accountType))
	}
	if openAIPlanType := strings.TrimSpace(filters.OpenAIPlanType); openAIPlanType != "" {
		predicates = append(predicates,
			dbaccount.PlatformEQ(service.PlatformOpenAI),
			dbaccount.TypeEQ(service.AccountTypeOAuth),
			buildOpenAIPlanTypePredicate(openAIPlanType),
		)
	}
	if status := strings.TrimSpace(filters.Status); status != "" {
		predicates = append(predicates, buildBulkAccountStatusPredicates(status)...)
	}
	if search, id := parseBulkAccountSearchFilter(filters.Search); id != nil {
		predicates = append(predicates, dbaccount.IDEQ(*id))
	} else if search != "" {
		predicates = append(predicates, dbaccount.NameContainsFold(search))
	}

	ungrouped, groupIDs, err := service.ParseAccountGroupFilter(filters.GroupIDs)
	if err != nil {
		return nil, err
	}
	if ungrouped {
		predicates = append(predicates, dbaccount.Not(dbaccount.HasAccountGroups()))
	} else if len(groupIDs) > 0 {
		if filters.GroupExact {
			predicates = append(predicates, exactAccountGroupSetPredicate(groupIDs))
		} else {
			predicates = append(predicates, dbaccount.HasAccountGroupsWith(accountGroupIDInPredicate(groupIDs)))
		}
	}

	excludeUngrouped, excludeIDs, err := service.ParseAccountGroupExcludeFilter(filters.GroupExcludeIDs)
	if err != nil {
		return nil, err
	}
	if excludeUngrouped {
		predicates = append(predicates, dbaccount.HasAccountGroups())
	}
	if len(excludeIDs) > 0 {
		predicates = append(predicates, dbaccount.Not(dbaccount.HasAccountGroupsWith(accountGroupIDInPredicate(excludeIDs))))
	}

	if privacyMode := strings.TrimSpace(filters.PrivacyMode); privacyMode != "" {
		predicates = append(predicates, buildAccountPrivacyModePredicate(privacyMode))
	}

	if hasRefreshToken := strings.TrimSpace(filters.HasRefreshToken); hasRefreshToken != "" {
		switch strings.ToLower(hasRefreshToken) {
		case "yes", "true", "1":
			predicates = append(predicates, buildAccountRefreshTokenPredicate(true))
		case "no", "false", "0":
			predicates = append(predicates, buildAccountRefreshTokenPredicate(false))
		default:
			return nil, errors.New("invalid refresh token filter")
		}
	}

	if lastUsedFilter := strings.TrimSpace(filters.LastUsedFilter); lastUsedFilter != "" {
		switch lastUsedFilter {
		case "unused":
			predicates = append(predicates, dbaccount.LastUsedAtIsNil())
		case "range":
			predicates = append(predicates, dbaccount.LastUsedAtNotNil())
			if filters.LastUsedStart != nil {
				predicates = append(predicates, dbaccount.LastUsedAtGTE(*filters.LastUsedStart))
			}
			if filters.LastUsedEnd != nil {
				predicates = append(predicates, dbaccount.LastUsedAtLT(*filters.LastUsedEnd))
			}
		default:
			return nil, errors.New("invalid last used filter")
		}
	}

	return predicates, nil
}

func (r *accountRepository) buildAccountFilterQuery(filters service.AccountListFilters) (*dbent.AccountQuery, error) {
	predicates, err := buildAccountFilterPredicates(filters)
	if err != nil {
		return nil, err
	}
	return r.client.Account.Query().Where(predicates...), nil
}

func (r *accountRepository) buildBulkAccountTargetQuery(filters service.AccountBulkFilter) (*dbent.AccountQuery, error) {
	return r.buildAccountFilterQuery(filters)
}

func (r *accountRepository) BulkUpdateByFilter(ctx context.Context, filter service.AccountBulkFilter, updates service.AccountBulkUpdate) (int64, error) {
	if updates.Schedulable == nil {
		return 0, nil
	}
	predicates, err := buildAccountFilterPredicates(filter)
	if err != nil {
		return 0, err
	}
	predicates = append(predicates, dbaccount.DeletedAtIsNil())
	rows, err := r.client.Account.Update().
		Where(predicates...).
		SetSchedulable(*updates.Schedulable).
		SetUpdatedAt(time.Now()).
		Save(ctx)
	if err != nil {
		return 0, err
	}
	if rows > 0 {
		if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventFullRebuild, nil, nil, nil); err != nil {
			logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue filter bulk update rebuild failed: err=%v", err)
		}
	}
	return int64(rows), nil
}

func buildBulkAccountStatusPredicates(status string) []dbpredicate.Account {
	now := time.Now()
	switch status {
	case service.StatusActive:
		return []dbpredicate.Account{
			dbaccount.StatusEQ(service.StatusActive),
			dbaccount.SchedulableEQ(true),
			tempUnschedulablePredicate(),
			notExpiredPredicate(now),
			dbaccount.Or(dbaccount.OverloadUntilIsNil(), dbaccount.OverloadUntilLTE(now)),
			dbaccount.Or(dbaccount.RateLimitResetAtIsNil(), dbaccount.RateLimitResetAtLTE(now)),
		}
	case "rate_limited":
		return []dbpredicate.Account{
			dbaccount.StatusEQ(service.StatusActive),
			dbaccount.RateLimitResetAtGT(now),
			tempUnschedulablePredicate(),
		}
	case "temp_unschedulable":
		return []dbpredicate.Account{
			dbaccount.StatusEQ(service.StatusActive),
			dbpredicate.Account(func(s *entsql.Selector) {
				col := s.C("temp_unschedulable_until")
				s.Where(entsql.And(
					entsql.Not(entsql.IsNull(col)),
					entsql.GT(col, entsql.Expr("NOW()")),
				))
			}),
		}
	case "unschedulable":
		return []dbpredicate.Account{
			dbaccount.StatusEQ(service.StatusActive),
			dbaccount.SchedulableEQ(false),
			dbaccount.Or(dbaccount.RateLimitResetAtIsNil(), dbaccount.RateLimitResetAtLTE(now)),
			dbpredicate.Account(func(s *entsql.Selector) {
				col := s.C("temp_unschedulable_until")
				s.Where(entsql.Or(
					entsql.IsNull(col),
					entsql.LTE(col, entsql.Expr("NOW()")),
				))
			}),
		}
	default:
		return []dbpredicate.Account{dbaccount.StatusEQ(status)}
	}
}

func bulkExactAccountGroupSetPredicate(groupIDs []int64) dbpredicate.Account {
	return exactAccountGroupSetPredicate(groupIDs)
}
