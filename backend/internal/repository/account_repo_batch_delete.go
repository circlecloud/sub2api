package repository

import (
	"context"
	"errors"
	"sort"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"

	entdialect "entgo.io/ent/dialect"
)

const accountBatchDeleteOutboxChunkSize = 500

func (r *accountRepository) PreviewBatchDeleteTargets(ctx context.Context, target service.AccountBatchDeleteTarget) (*service.AccountBatchDeletePreview, error) {
	if r == nil || r.client == nil {
		return nil, errors.New("account repository is unavailable")
	}
	accounts, directIDs, missingIDs, err := r.resolveBatchDeleteTargets(ctx, r.client, target, false)
	if err != nil {
		return nil, err
	}
	return buildAccountBatchDeletePreview(accounts, directIDs, missingIDs), nil
}

func (r *accountRepository) DeleteBatchAccounts(ctx context.Context, target service.AccountBatchDeleteTarget, expectedTargetHash string) (*service.AccountBatchDeleteResult, error) {
	if r == nil || r.client == nil {
		return nil, errors.New("account repository is unavailable")
	}
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	txCtx := dbent.NewTxContext(ctx, tx)
	txClient := tx.Client()
	exec, ok := txClient.Driver().(sqlExecutor)
	if !ok {
		return nil, errors.New("account delete transaction does not support SQL execution")
	}
	if err := lockAccountBatchDeleteTables(txCtx, txClient, exec); err != nil {
		return nil, err
	}

	accounts, directIDs, missingIDs, err := r.resolveBatchDeleteTargets(txCtx, txClient, target, true)
	if err != nil {
		return nil, err
	}
	preview := buildAccountBatchDeletePreview(accounts, directIDs, missingIDs)
	if preview.TargetHash != expectedTargetHash {
		return nil, service.ErrAccountBatchDeleteTargetChanged
	}
	if len(preview.TargetIDs) == 0 {
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return accountBatchDeleteResult(preview, nil, false, accounts), nil
	}

	idsArg := pq.Array(preview.TargetIDs)
	groupIDs, err := loadAccountGroupIDsByAccountIDsWithClient(txCtx, txClient, preview.TargetIDs)
	if err != nil {
		return nil, err
	}
	if _, err := exec.ExecContext(txCtx, `DELETE FROM account_groups WHERE account_id = ANY($1)`, idsArg); err != nil {
		return nil, err
	}
	if _, err := exec.ExecContext(txCtx, `DELETE FROM scheduled_test_plans WHERE account_id = ANY($1)`, idsArg); err != nil {
		return nil, err
	}
	// Soft deletion does not fire FK ON DELETE actions. Preserve history tables,
	// and explicitly detach live resources that are documented as surviving the
	// account lifecycle.
	if _, err := exec.ExecContext(txCtx, `UPDATE mail_code_mailboxes SET bound_account_id = NULL, updated_at = NOW() WHERE bound_account_id = ANY($1) AND deleted_at IS NULL`, idsArg); err != nil {
		return nil, err
	}
	if _, err := exec.ExecContext(txCtx, `UPDATE channel_monitors SET account_id = NULL, updated_at = NOW() WHERE account_id = ANY($1)`, idsArg); err != nil {
		return nil, err
	}

	routingGroupIDs, err := removeBatchDeletedAccountsFromModelRouting(txCtx, exec, preview.TargetIDs)
	if err != nil {
		return nil, err
	}
	groupIDs = mergeSortedPositiveIDs(groupIDs, routingGroupIDs)
	pricingChanged, err := removeBatchDeletedAccountsFromStatsPricing(txCtx, exec, preview.TargetIDs)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	updated := 0
	for _, chunk := range chunkPositiveInt64s(preview.TargetIDs, accountRepoIDBatchChunkSize) {
		chunkUpdated, err := txClient.Account.Update().
			Where(dbaccount.IDIn(chunk...), dbaccount.DeletedAtIsNil()).
			SetDeletedAt(now).
			SetSchedulable(false).
			SetUpdatedAt(now).
			Save(txCtx)
		if err != nil {
			return nil, err
		}
		updated += chunkUpdated
	}
	if updated != len(preview.TargetIDs) {
		return nil, service.ErrAccountBatchDeleteTargetChanged
	}
	if err := enqueueAccountBatchDeleteOutbox(txCtx, exec, preview.TargetIDs, groupIDs); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}

	cacheCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	r.deleteSchedulerAccountSnapshots(cacheCtx, preview.TargetIDs)
	cancel()
	return accountBatchDeleteResult(preview, groupIDs, pricingChanged, accounts), nil
}

// CreateShadowWithAccountGroups serializes linked-shadow creation with batch
// account deletion. It re-checks the parent under the same table lock used by
// delete confirmation, preventing a shadow from being inserted after its parent
// has been soft-deleted.
func (r *accountRepository) CreateShadowWithAccountGroups(ctx context.Context, parentID int64, shadow *service.Account, groups []service.AccountGroup) error {
	if r == nil || r.client == nil || shadow == nil || parentID <= 0 {
		return service.ErrAccountNilInput
	}
	isSIWC := shadow.UpstreamProtocolOrDefault() == service.UpstreamProtocolSIWC
	if isSIWC && (!shadow.IsSIWCShadow() || *shadow.ParentAccountID != parentID || shadow.ID != 0) {
		return service.ErrOpenAISiwcCreationAuthorizationRequired
	}
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	txCtx := dbent.NewTxContext(ctx, tx)
	txClient := tx.Client()
	exec, ok := txClient.Driver().(sqlExecutor)
	if !ok {
		return errors.New("shadow account transaction does not support SQL execution")
	}
	if isSIWC {
		clientID := shadow.GetCredential("client_id")
		if _, err := exec.ExecContext(txCtx, "SELECT pg_advisory_xact_lock($1)", openAIRegistrationLockID(clientID)); err != nil {
			return err
		}
		// Acquire the ordinary write lock before the parent row, matching batch deletion's lock order.
		if _, err := exec.ExecContext(txCtx, "LOCK TABLE accounts IN ROW EXCLUSIVE MODE"); err != nil {
			return err
		}
	} else if txClient.Driver().Dialect() == entdialect.Postgres {
		if _, err := exec.ExecContext(txCtx, `LOCK TABLE accounts, account_groups, groups IN SHARE ROW EXCLUSIVE MODE`); err != nil {
			return err
		}
	}
	parentEntity, err := txClient.Account.Query().
		Where(dbaccount.IDEQ(parentID), dbaccount.DeletedAtIsNil()).
		ForUpdate().
		Only(txCtx)
	if err != nil {
		return translatePersistenceError(err, service.ErrAccountNotFound, nil)
	}
	// The preflight account may have changed before this transaction obtained its lock.
	parent := accountEntityToService(parentEntity)
	errorPrefix := "SPARK_SHADOW_"
	if shadow.UpstreamProtocolOrDefault() == service.UpstreamProtocolExcel {
		errorPrefix = "EXCEL_SHADOW_"
	}
	if isSIWC {
		if parent.ID != parentID {
			return service.ErrAccountNotFound
		}
		identity, err := service.SIWCShadowParentIdentity(parent)
		if err != nil {
			return infraerrors.Conflict("OPENAI_SIWC_PARENT_CHANGED", "SIWC shadow parent identity has changed").WithCause(err)
		}
		if err := service.ValidateSIWCShadowCreatePermit(txCtx, shadow, identity); err != nil {
			return err
		}
		if shadow.GetCredential(service.SIWCShadowParentIdentityCredentialKey) != identity {
			return service.ErrOpenAISiwcCreationAuthorizationRequired
		}
		exists, err := txClient.Account.Query().Where(
			dbaccount.ParentAccountIDEQ(parentID), dbaccount.UpstreamProtocolEQ(dbaccount.UpstreamProtocolSiwc), dbaccount.DeletedAtIsNil(),
		).Exist(txCtx)
		if err != nil {
			return err
		}
		if exists {
			return infraerrors.Conflict("OPENAI_SIWC_SHADOW_ALREADY_EXISTS", "parent account already has a SIWC shadow")
		}
		transactionRepo := &accountRepository{client: txClient, sql: txClient}
		if err := service.ValidateOpenAISiwcClientIDOwnership(txCtx, transactionRepo, 0, shadow.GetCredential("client_id")); err != nil {
			return err
		}
	} else {
		if !parent.IsOpenAIOAuth() || (shadow.UpstreamProtocolOrDefault() != service.UpstreamProtocolExcel && parent.Type != service.AccountTypeOAuth) {
			return infraerrors.BadRequest(errorPrefix+"INVALID_PARENT", "shadow requires an OpenAI OAuth parent account")
		}
		if parent.IsShadow() {
			return infraerrors.BadRequest(errorPrefix+"PARENT_IS_SHADOW", "shadow parent must be a real account, not another shadow")
		}
	}
	created := *shadow
	created.ParentAccountID = &parentID
	if created.IsSparkShadow() {
		created.ProxyID = parent.ProxyID
		created.Proxy = parent.Proxy
		created.Extra = normalizeJSONMap(copyJSONMap(created.Extra))
		created.Extra["openai_long_context_billing_enabled"] = parent.IsOpenAILongContextBillingEnabled()
		delete(created.Extra, service.AccountProxyPoolConfigExtraKey)
		if pool, configured := parent.GetProxyPoolConfig(); configured {
			created.Extra[service.AccountProxyPoolConfigExtraKey] = map[string]any{"count": pool.Count, "concurrency": pool.Concurrency}
		}
	}
	groupIDs := make([]int64, 0, len(groups))
	for _, group := range groups {
		groupIDs = append(groupIDs, group.GroupID)
	}
	if isSIWC {
		if err := lockLiveGroups(txCtx, exec, groupIDs); err != nil {
			return err
		}
		if err := insertAccountRecord(txCtx, txClient, &created); err != nil {
			return err
		}
	} else if err := createAccountRecord(txCtx, txClient, &created); err != nil {
		return err
	}
	created.GroupIDs = append([]int64(nil), groupIDs...)
	created.AccountGroups = append([]service.AccountGroup(nil), groups...)
	if len(groups) > 0 {
		builders := make([]*dbent.AccountGroupCreate, 0, len(groups))
		for index, group := range groups {
			created.AccountGroups[index].AccountID = created.ID
			builders = append(builders, txClient.AccountGroup.Create().
				SetAccountID(created.ID).
				SetGroupID(group.GroupID).
				SetPriority(group.Priority))
		}
		if _, err := txClient.AccountGroup.CreateBulk(builders...).Save(txCtx); err != nil {
			return err
		}
	}
	if err := enqueueSchedulerOutbox(txCtx, exec, service.SchedulerOutboxEventAccountChanged, &created.ID, nil, buildSchedulerGroupPayload(groupIDs)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	*shadow = created
	return nil
}

func lockAccountBatchDeleteTables(ctx context.Context, client *dbent.Client, exec sqlExecutor) error {
	if client == nil || client.Driver().Dialect() != entdialect.Postgres {
		return nil
	}
	_, err := exec.ExecContext(ctx, `LOCK TABLE accounts, account_groups, scheduled_test_plans, mail_code_mailboxes, channel_monitors, groups, channel_account_stats_pricing_rules IN SHARE ROW EXCLUSIVE MODE`)
	return err
}

func (r *accountRepository) resolveBatchDeleteTargets(ctx context.Context, client *dbent.Client, target service.AccountBatchDeleteTarget, lock bool) ([]*dbent.Account, []int64, []int64, error) {
	if client == nil {
		return nil, nil, nil, errors.New("account repository is unavailable")
	}
	requestedIDs := service.NormalizePositiveInt64IDs(target.AccountIDs)
	direct := make([]*dbent.Account, 0, len(requestedIDs))
	switch {
	case len(requestedIDs) > 0 && target.Filters == nil:
		for _, chunk := range chunkPositiveInt64s(requestedIDs, accountRepoIDBatchChunkSize) {
			query := client.Account.Query().
				Where(dbaccount.IDIn(chunk...)).
				Order(dbent.Asc(dbaccount.FieldID))
			if lock {
				query = query.ForUpdate()
			}
			accounts, err := query.All(ctx)
			if err != nil {
				return nil, nil, nil, err
			}
			direct = append(direct, accounts...)
		}
	case len(requestedIDs) == 0 && target.Filters != nil:
		predicates, err := buildAccountFilterPredicates(*target.Filters)
		if err != nil {
			return nil, nil, nil, err
		}
		query := client.Account.Query().
			Where(predicates...).
			Order(dbent.Asc(dbaccount.FieldID))
		if lock {
			query = query.ForUpdate()
		}
		direct, err = query.All(ctx)
		if err != nil {
			return nil, nil, nil, err
		}
	default:
		return nil, nil, nil, errors.New("exactly one of account_ids or filters must be provided")
	}

	directByID := make(map[int64]*dbent.Account, len(direct))
	for _, account := range direct {
		if account != nil && account.ID > 0 {
			directByID[account.ID] = account
		}
	}
	directIDs := make([]int64, 0, len(directByID))
	for accountID := range directByID {
		directIDs = append(directIDs, accountID)
	}
	sort.Slice(directIDs, func(i, j int) bool { return directIDs[i] < directIDs[j] })

	missingIDs := make([]int64, 0)
	for _, accountID := range requestedIDs {
		if _, ok := directByID[accountID]; !ok {
			missingIDs = append(missingIDs, accountID)
		}
	}

	all := make(map[int64]*dbent.Account, len(directByID))
	parentIDs := make([]int64, 0, len(directByID))
	for _, accountID := range directIDs {
		account := directByID[accountID]
		all[accountID] = account
		if account.ParentAccountID == nil {
			parentIDs = append(parentIDs, accountID)
		}
	}
	for _, chunk := range chunkPositiveInt64s(parentIDs, accountRepoIDBatchChunkSize) {
		query := client.Account.Query().Where(
			dbaccount.ParentAccountIDIn(chunk...),
		).Order(dbent.Asc(dbaccount.FieldID))
		if lock {
			query = query.ForUpdate()
		}
		shadows, err := query.All(ctx)
		if err != nil {
			return nil, nil, nil, err
		}
		for _, shadow := range shadows {
			if shadow != nil && shadow.ID > 0 {
				all[shadow.ID] = shadow
			}
		}
	}

	accounts := make([]*dbent.Account, 0, len(all))
	for _, account := range all {
		accounts = append(accounts, account)
	}
	sort.Slice(accounts, func(i, j int) bool { return accounts[i].ID < accounts[j].ID })
	return accounts, directIDs, missingIDs, nil
}

func buildAccountBatchDeletePreview(accounts []*dbent.Account, directIDs, missingIDs []int64) *service.AccountBatchDeletePreview {
	directSet := make(map[int64]struct{}, len(directIDs))
	for _, id := range directIDs {
		directSet[id] = struct{}{}
	}
	platformSet := make(map[string]struct{}, len(accounts))
	typeSet := make(map[string]struct{}, len(accounts))
	targetIDs := make([]int64, 0, len(accounts))
	previewAccounts := make([]service.AccountBatchDeletePreviewAccount, 0, len(accounts))
	var shadowCount int64
	for _, account := range accounts {
		if account == nil || account.ID <= 0 {
			continue
		}
		targetIDs = append(targetIDs, account.ID)
		if account.Platform != "" {
			platformSet[account.Platform] = struct{}{}
		}
		if account.Type != "" {
			typeSet[account.Type] = struct{}{}
		}
		_, direct := directSet[account.ID]
		isShadow := !direct
		if isShadow {
			shadowCount++
		}
		previewAccounts = append(previewAccounts, service.AccountBatchDeletePreviewAccount{
			ID: account.ID, Name: account.Name, Platform: account.Platform, Type: account.Type,
			ParentAccountID: account.ParentAccountID, IsShadow: isShadow, UpstreamProtocol: accountEntityToService(account).UpstreamProtocolOrDefault(),
		})
	}
	return &service.AccountBatchDeletePreview{
		Count:        int64(len(targetIDs)),
		DirectCount:  int64(len(directIDs)),
		ShadowCount:  shadowCount,
		MissingCount: int64(len(missingIDs)),
		Platforms:    mapStringKeysSorted(platformSet),
		Types:        mapStringKeysSorted(typeSet),
		TargetHash:   service.AccountBatchDeleteTargetHash(targetIDs),
		Accounts:     previewAccounts,
		TargetIDs:    targetIDs,
		DirectIDs:    append([]int64{}, directIDs...),
		MissingIDs:   append([]int64{}, missingIDs...),
	}
}

func accountBatchDeleteResult(preview *service.AccountBatchDeletePreview, groupIDs []int64, pricingChanged bool, accounts []*dbent.Account) *service.AccountBatchDeleteResult {
	if preview == nil {
		return &service.AccountBatchDeleteResult{}
	}
	deletedAccounts := make([]*service.Account, 0, len(accounts))
	for _, account := range accounts {
		if converted := accountEntityToService(account); converted != nil {
			deletedAccounts = append(deletedAccounts, converted)
		}
	}
	return &service.AccountBatchDeleteResult{
		DeletedCount:          preview.Count,
		DeletedIDs:            append([]int64{}, preview.TargetIDs...),
		DirectDeletedCount:    preview.DirectCount,
		DirectDeletedIDs:      append([]int64{}, preview.DirectIDs...),
		MissingCount:          preview.MissingCount,
		MissingIDs:            append([]int64{}, preview.MissingIDs...),
		ShadowCount:           preview.ShadowCount,
		AffectedGroupIDs:      append([]int64{}, groupIDs...),
		ChannelPricingChanged: pricingChanged,
		DeletedAccounts:       deletedAccounts,
	}
}

func removeBatchDeletedAccountsFromModelRouting(ctx context.Context, exec sqlExecutor, accountIDs []int64) ([]int64, error) {
	rows, err := exec.QueryContext(ctx, `
		WITH rebuilt AS (
			SELECT source.id,
				COALESCE(jsonb_object_agg(entry.key, COALESCE((
					SELECT jsonb_agg(item.value ORDER BY item.ordinality)
					FROM (
						SELECT element.value, element.ordinality,
							CASE WHEN jsonb_typeof(element.value) = 'number' AND element.value #>> '{}' ~ '^[0-9]+$'
								THEN (element.value #>> '{}')::bigint END AS account_id
						FROM jsonb_array_elements(CASE WHEN jsonb_typeof(entry.value) = 'array' THEN entry.value ELSE '[]'::jsonb END)
							WITH ORDINALITY AS element(value, ordinality)
					) AS item
					WHERE item.account_id IS NULL OR NOT (item.account_id = ANY($1))
				), '[]'::jsonb)), '{}'::jsonb) AS value
			FROM groups AS source
			CROSS JOIN LATERAL jsonb_each(CASE WHEN jsonb_typeof(source.model_routing) = 'object' THEN source.model_routing ELSE '{}'::jsonb END) AS entry(key, value)
			WHERE jsonb_typeof(source.model_routing) = 'object' AND source.model_routing <> '{}'::jsonb
			GROUP BY source.id
		), updated AS (
			UPDATE groups AS target
			SET model_routing = rebuilt.value, updated_at = NOW()
			FROM rebuilt
			WHERE target.id = rebuilt.id AND target.model_routing IS DISTINCT FROM rebuilt.value
			RETURNING target.id
		)
		SELECT id FROM updated ORDER BY id
	`, pq.Array(accountIDs))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	ids := make([]int64, 0)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func removeBatchDeletedAccountsFromStatsPricing(ctx context.Context, exec sqlExecutor, accountIDs []int64) (bool, error) {
	result, err := exec.ExecContext(ctx, `
		UPDATE channel_account_stats_pricing_rules
		SET account_ids = COALESCE((
			SELECT array_agg(existing.account_id ORDER BY existing.ordinality)
			FROM unnest(account_ids) WITH ORDINALITY AS existing(account_id, ordinality)
			WHERE NOT (existing.account_id = ANY($1))
		), '{}'::bigint[]), updated_at = NOW()
		WHERE account_ids && $1::bigint[]
	`, pq.Array(accountIDs))
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	return affected > 0, err
}

func enqueueAccountBatchDeleteOutbox(ctx context.Context, exec sqlExecutor, accountIDs, groupIDs []int64) error {
	for start := 0; start < len(accountIDs); start += accountBatchDeleteOutboxChunkSize {
		end := start + accountBatchDeleteOutboxChunkSize
		if end > len(accountIDs) {
			end = len(accountIDs)
		}
		payload := map[string]any{"account_ids": accountIDs[start:end]}
		if len(groupIDs) > 0 {
			payload["group_ids"] = groupIDs
		}
		if err := enqueueSchedulerOutbox(ctx, exec, service.SchedulerOutboxEventAccountBulkChanged, nil, nil, payload); err != nil {
			return err
		}
	}
	return nil
}

func mergeSortedPositiveIDs(values ...[]int64) []int64 {
	seen := make(map[int64]struct{})
	for _, ids := range values {
		for _, id := range ids {
			if id > 0 {
				seen[id] = struct{}{}
			}
		}
	}
	return sortedPositiveIDSet(seen)
}

func sortedPositiveIDSet(values map[int64]struct{}) []int64 {
	out := make([]int64, 0, len(values))
	for id := range values {
		if id > 0 {
			out = append(out, id)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func mapStringKeysSorted(values map[string]struct{}) []string {
	out := make([]string, 0, len(values))
	for value := range values {
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}
