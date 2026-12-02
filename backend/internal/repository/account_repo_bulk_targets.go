package repository

import (
	"context"
	"sort"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func (r *accountRepository) PreviewBulkUpdateTargets(ctx context.Context, filter service.AccountBulkFilter) (*service.BulkAccountTargetPreview, error) {
	q, err := r.buildBulkAccountTargetQuery(filter)
	if err != nil {
		return nil, err
	}
	// Read only identity columns, but include every matching account. Count and
	// capabilities share the same snapshot and never depend on list pagination.
	rows, err := q.Select(dbaccount.FieldID, dbaccount.FieldPlatform, dbaccount.FieldType,
		dbaccount.FieldParentAccountID, dbaccount.FieldQuotaDimension, dbaccount.FieldUpstreamProtocol).All(ctx)
	if err != nil {
		return nil, err
	}

	platforms, types := collectBulkTargetPlatformTypes(rows)
	identities := make([]*service.Account, 0, len(rows))
	for _, row := range rows {
		identities = append(identities, &service.Account{ID: row.ID, Platform: row.Platform, Type: row.Type,
			ParentAccountID: row.ParentAccountID, QuotaDimension: string(row.QuotaDimension), UpstreamProtocol: string(row.UpstreamProtocol)})
	}
	return &service.BulkAccountTargetPreview{
		Count: int64(len(rows)), Platforms: platforms, Types: types,
		Capabilities: service.SummarizeBulkAccountCapabilities(identities),
	}, nil
}

func (r *accountRepository) ResolveBulkUpdateTargets(ctx context.Context, filter service.AccountBulkFilter) ([]service.BulkAccountTargetRef, error) {
	q, err := r.buildBulkAccountTargetQuery(filter)
	if err != nil {
		return nil, err
	}
	rows, err := q.
		Select(dbaccount.FieldID, dbaccount.FieldPlatform, dbaccount.FieldType,
			dbaccount.FieldParentAccountID, dbaccount.FieldQuotaDimension, dbaccount.FieldUpstreamProtocol).
		Order(dbent.Asc(dbaccount.FieldID)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]service.BulkAccountTargetRef, 0, len(rows))
	for _, row := range rows {
		if row == nil || row.ID <= 0 {
			continue
		}
		out = append(out, service.BulkAccountTargetRef{
			ID:       row.ID,
			Platform: row.Platform,
			Type:     row.Type, ParentAccountID: row.ParentAccountID,
			QuotaDimension: string(row.QuotaDimension), UpstreamProtocol: string(row.UpstreamProtocol),
		})
	}
	return out, nil
}

func collectBulkTargetPlatformTypes(rows []*dbent.Account) ([]string, []string) {
	platformSet := make(map[string]struct{}, len(rows))
	typeSet := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		if row.Platform != "" {
			platformSet[row.Platform] = struct{}{}
		}
		if row.Type != "" {
			typeSet[row.Type] = struct{}{}
		}
	}
	platforms := make([]string, 0, len(platformSet))
	for platform := range platformSet {
		platforms = append(platforms, platform)
	}
	types := make([]string, 0, len(typeSet))
	for typ := range typeSet {
		types = append(types, typ)
	}
	sort.Strings(platforms)
	sort.Strings(types)
	return platforms, types
}
