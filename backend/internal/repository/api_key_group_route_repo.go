package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

type sqlDBTX interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

type sqlTxStarter interface {
	BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error)
}

type apiKeyGroupRouteRepository struct {
	db        sqlDBTX
	txStarter sqlTxStarter
	groupRepo service.GroupRepository
}

func NewAPIKeyGroupRouteRepository(sqlDB *sql.DB, groupRepo service.GroupRepository) service.APIKeyGroupRouteRepository {
	return &apiKeyGroupRouteRepository{db: sqlDB, txStarter: sqlDB, groupRepo: groupRepo}
}

func newAPIKeyGroupRouteRepositoryWithSQL(sqlDB sqlDBTX, txStarter sqlTxStarter, groupRepo service.GroupRepository) service.APIKeyGroupRouteRepository {
	return &apiKeyGroupRouteRepository{db: sqlDB, txStarter: txStarter, groupRepo: groupRepo}
}

func (r *apiKeyGroupRouteRepository) EnableByAPIKeyID(ctx context.Context, apiKeyID int64, groupIDs []int64) error {
	ids, err := normalizeAPIKeyGroupRouteIDs(groupIDs)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(ids)
	if err != nil {
		return err
	}

	return r.runInTx(ctx, func(tx sqlDBTX) error {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO api_key_group_routes (api_key_id, group_ids, created_at, updated_at)
			VALUES ($1, $2::jsonb, NOW(), NOW())
			ON CONFLICT (api_key_id) DO UPDATE
			SET group_ids = EXCLUDED.group_ids,
				updated_at = NOW()
		`, apiKeyID, string(payload)); err != nil {
			return err
		}

		result, err := tx.ExecContext(ctx, `
			UPDATE api_keys
			SET group_id = $2, updated_at = NOW()
			WHERE id = $1 AND deleted_at IS NULL
		`, apiKeyID, ids[0])
		if err != nil {
			return err
		}
		return requireAffectedAPIKey(result)
	})
}

func (r *apiKeyGroupRouteRepository) DisableByAPIKeyID(ctx context.Context, apiKeyID int64, fallbackGroupID int64) error {
	if fallbackGroupID <= 0 {
		return errors.New("fallback group id must be non-zero")
	}

	return r.replaceRouteWithGroupID(ctx, apiKeyID, fallbackGroupID)
}

func (r *apiKeyGroupRouteRepository) UnbindByAPIKeyID(ctx context.Context, apiKeyID int64) error {
	return r.runInTx(ctx, func(tx sqlDBTX) error {
		if err := deleteAPIKeyGroupRoute(ctx, tx, apiKeyID); err != nil {
			return err
		}

		result, err := tx.ExecContext(ctx, `
			UPDATE api_keys
			SET group_id = NULL, updated_at = NOW()
			WHERE id = $1 AND deleted_at IS NULL
		`, apiKeyID)
		if err != nil {
			return err
		}
		return requireAffectedAPIKey(result)
	})
}

func (r *apiKeyGroupRouteRepository) replaceRouteWithGroupID(ctx context.Context, apiKeyID int64, fallbackGroupID int64) error {
	return r.runInTx(ctx, func(tx sqlDBTX) error {
		if err := deleteAPIKeyGroupRoute(ctx, tx, apiKeyID); err != nil {
			return err
		}

		result, err := tx.ExecContext(ctx, `
			UPDATE api_keys
			SET group_id = $2, updated_at = NOW()
			WHERE id = $1 AND deleted_at IS NULL
		`, apiKeyID, fallbackGroupID)
		if err != nil {
			return err
		}
		return requireAffectedAPIKey(result)
	})
}

func deleteAPIKeyGroupRoute(ctx context.Context, tx sqlDBTX, apiKeyID int64) error {
	_, err := tx.ExecContext(ctx, `
		DELETE FROM api_key_group_routes
		WHERE api_key_id = $1
	`, apiKeyID)
	return err
}

func (r *apiKeyGroupRouteRepository) GetByAPIKeyID(ctx context.Context, apiKeyID int64) (*service.APIKeyGroupRoute, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT api_key_id, group_ids, created_at, updated_at
		FROM api_key_group_routes
		WHERE api_key_id = $1
	`, apiKeyID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, nil
	}
	route, err := r.scanRouteRows(rows)
	if err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := r.hydrateGroups(ctx, []*service.APIKeyGroupRoute{route}); err != nil {
		return nil, err
	}
	return route, nil
}

func (r *apiKeyGroupRouteRepository) GetByAPIKeyIDs(ctx context.Context, apiKeyIDs []int64) (map[int64]*service.APIKeyGroupRoute, error) {
	routes := make(map[int64]*service.APIKeyGroupRoute)
	if len(apiKeyIDs) == 0 {
		return routes, nil
	}

	rows, err := r.db.QueryContext(ctx, `
		SELECT api_key_id, group_ids, created_at, updated_at
		FROM api_key_group_routes
		WHERE api_key_id = ANY($1)
	`, pq.Array(apiKeyIDs))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	orderedRoutes := make([]*service.APIKeyGroupRoute, 0)
	for rows.Next() {
		route, err := r.scanRouteRows(rows)
		if err != nil {
			return nil, err
		}
		routes[route.APIKeyID] = route
		orderedRoutes = append(orderedRoutes, route)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := r.hydrateGroups(ctx, orderedRoutes); err != nil {
		return nil, err
	}
	return routes, nil
}

func (r *apiKeyGroupRouteRepository) ListAPIKeyIDsByGroupID(ctx context.Context, groupID int64) ([]int64, error) {
	payload, err := json.Marshal([]int64{groupID})
	if err != nil {
		return nil, err
	}

	rows, err := r.db.QueryContext(ctx, `
		SELECT api_key_id
		FROM api_key_group_routes
		WHERE group_ids @> $1::jsonb
		ORDER BY api_key_id
	`, string(payload))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return ids, nil
}

func (r *apiKeyGroupRouteRepository) runInTx(ctx context.Context, fn func(tx sqlDBTX) error) error {
	if r == nil || r.db == nil {
		return errors.New("nil api key group route repository db")
	}
	if tx := dbent.TxFromContext(ctx); tx != nil {
		return fn(tx)
	}
	if r.txStarter == nil {
		return fn(r.db)
	}
	tx, err := r.txStarter.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

type apiKeyGroupRouteScanner interface {
	Scan(dest ...any) error
}

type apiKeyGroupRouteRows interface {
	Scan(dest ...any) error
}

func (r *apiKeyGroupRouteRepository) scanRoute(ctx context.Context, row apiKeyGroupRouteScanner) (*service.APIKeyGroupRoute, error) {
	_ = ctx
	return scanAPIKeyGroupRoute(row)
}

func (r *apiKeyGroupRouteRepository) scanRouteRows(rows apiKeyGroupRouteRows) (*service.APIKeyGroupRoute, error) {
	return scanAPIKeyGroupRoute(rows)
}

func scanAPIKeyGroupRoute(scanner interface{ Scan(dest ...any) error }) (*service.APIKeyGroupRoute, error) {
	var route service.APIKeyGroupRoute
	var rawGroupIDs []byte
	if err := scanner.Scan(&route.APIKeyID, &rawGroupIDs, &route.CreatedAt, &route.UpdatedAt); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(rawGroupIDs, &route.GroupIDs); err != nil {
		return nil, fmt.Errorf("decode api key group route group_ids: %w", err)
	}
	return &route, nil
}

func (r *apiKeyGroupRouteRepository) hydrateGroups(ctx context.Context, routes []*service.APIKeyGroupRoute) error {
	if len(routes) == 0 {
		return nil
	}
	if r.groupRepo == nil {
		return errors.New("nil group repository")
	}

	cache := make(map[int64]*service.Group)
	for _, route := range routes {
		if route == nil {
			continue
		}
		route.Groups = make([]*service.Group, 0, len(route.GroupIDs))
		for _, groupID := range route.GroupIDs {
			g, ok := cache[groupID]
			if !ok {
				loaded, err := r.groupRepo.GetByIDLite(ctx, groupID)
				if err != nil {
					return err
				}
				g = loaded
				cache[groupID] = g
			}
			route.Groups = append(route.Groups, g)
		}
	}
	return nil
}

func normalizeAPIKeyGroupRouteIDs(groupIDs []int64) ([]int64, error) {
	ids := make([]int64, 0, len(groupIDs))
	seen := make(map[int64]struct{}, len(groupIDs))
	for _, id := range groupIDs {
		if id <= 0 {
			return nil, errors.New("group ids must be positive")
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil, errors.New("group ids must be non-empty")
	}
	return ids, nil
}

func requireAffectedAPIKey(result sql.Result) error {
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrAPIKeyNotFound
	}
	return nil
}
