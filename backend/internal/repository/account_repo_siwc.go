package repository

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"hash/fnv"
	"strings"

	"entgo.io/ent/dialect"
	"entgo.io/ent/dialect/sql"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	dbaccountgroup "github.com/Wei-Shaw/sub2api/ent/accountgroup"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func openAIRegistrationLockID(clientID string) int64 {
	hash := fnv.New64a()
	_, _ = hash.Write([]byte("openai-client-registration:" + strings.TrimSpace(clientID)))
	return int64(hash.Sum64())
}

// Unicode White_Space matches strings.TrimSpace, including historical IDs with tabs or non-ASCII spaces.
const openAIClientIDWhitespace = "\t\n\v\f\r \u0085\u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000"

const openAISiwcFlowSQL = "TRANSLATE(BTRIM(COALESCE(credentials ->> 'oauth_flow',''), '" + openAIClientIDWhitespace + "'), 'ABCDEFGHIJKLMNOPQRSTUVWXYZ', 'abcdefghijklmnopqrstuvwxyz') = 'siwc'"

const openAISiwcShadowShapeSQL = "platform = 'openai' AND type = 'oauth' AND upstream_protocol = 'siwc' AND quota_dimension = 'global' AND parent_account_id > 0 AND parent_account_id <> id AND "
const openAISiwcShadowSQL = openAISiwcShadowShapeSQL + openAISiwcFlowSQL

func openAISiwcShadowCondition(s *sql.Selector) *sql.Predicate {
	if s.Dialect() == dialect.Postgres {
		return sql.ExprP(openAISiwcShadowSQL)
	}
	return sql.ExprP(openAISiwcShadowShapeSQL+"LOWER(TRIM(COALESCE(credentials ->> 'oauth_flow',''), ?)) = 'siwc'", openAIClientIDWhitespace)
}

func openAISiwcShadowPredicate(s *sql.Selector) {
	s.Where(openAISiwcShadowCondition(s))
}

// InitializeSIWCShadowParentIdentity merges the two authorization fields only
// while the verified legacy credentials still describe the stored parent.
func (r *accountRepository) InitializeSIWCShadowParentIdentity(ctx context.Context, expected *service.Account, email, marker string) (bool, error) {
	if expected == nil || email == "" || marker == "" {
		return false, errors.New("SIWC parent identity snapshot is required")
	}
	if service.ValidateSIWCShadowParent(expected) == nil {
		return false, nil
	}
	top, session := service.SIWCParentCredentialSnapshot(expected.Credentials)
	topJSON, err := json.Marshal(top)
	if err != nil {
		return false, err
	}
	sessionJSON, err := json.Marshal(session)
	if err != nil {
		return false, err
	}
	noMatch := errors.New("SIWC parent identity snapshot changed")
	err = r.executeLoginCredentialMutation(ctx, expected.ID, `
		UPDATE accounts SET credentials = credentials || jsonb_build_object(
			'authorized_email', $3::text, 'openai_authorized_identity', $4::text), updated_at = NOW()
		WHERE id = $5 AND deleted_at IS NULL AND parent_account_id IS NULL
			AND platform = 'openai' AND type = $6 AND type IN ('oauth', 'web')
			AND upstream_protocol = 'default' AND quota_dimension = 'global'
			AND NOT EXISTS (SELECT 1 FROM jsonb_each($1::jsonb) AS expected
				WHERE COALESCE(credentials -> expected.key, 'null'::jsonb) <> expected.value)
			AND NOT EXISTS (SELECT 1 FROM jsonb_each($2::jsonb) AS expected
				WHERE COALESCE(credentials -> 'session' -> expected.key, 'null'::jsonb) <> expected.value)
	`, []any{string(topJSON), string(sessionJSON), email, marker, expected.ID, expected.Type}, noMatch)
	if errors.Is(err, noMatch) {
		return false, nil
	}
	return err == nil, err
}

type openAIRegistrationTransactionKey struct{}

func stringValueForSIWC(value any) string { text, _ := value.(string); return text }

func hasSIWCFlow(credentials map[string]any) bool {
	flow, _ := service.NormalizeOpenAIOAuthFlow(stringValueForSIWC(credentials["oauth_flow"]))
	return flow == service.UpstreamProtocolSIWC
}

func needsOpenAIRegistrationGuard(platform string, credentials map[string]any) bool {
	clientID, _ := credentials["client_id"].(string)
	clientID = strings.TrimSpace(clientID)
	if platform != service.PlatformOpenAI || clientID == "" {
		return false
	}
	// These shared official clients cannot be issued as SIWC registrations.
	switch clientID {
	case openai.ClientID, openai.WebOAuthClientID, openai.ChatGPTWebOAuthClientID, openai.ExcelWebOAuthClientID:
		return false
	}
	return true
}

func (r *accountRepository) withOpenAIRegistrationTransaction(ctx context.Context, operation func(context.Context, *accountRepository) error) error {
	if existing := dbent.TxFromContext(ctx); existing != nil {
		return operation(context.WithValue(ctx, openAIRegistrationTransactionKey{}, true), &accountRepository{client: existing.Client(), sql: existing.Client(), schedulerCache: nil})
	}
	if r.client == nil {
		return errors.New("OpenAI registration transaction is unavailable")
	}
	tx, err := r.client.Tx(ctx)
	if errors.Is(err, dbent.ErrTxStarted) {
		return operation(context.WithValue(ctx, openAIRegistrationTransactionKey{}, true), r)
	}
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	txCtx := context.WithValue(dbent.NewTxContext(ctx, tx), openAIRegistrationTransactionKey{}, true)
	scoped := &accountRepository{client: tx.Client(), sql: tx.Client(), schedulerCache: nil}
	if err := operation(txCtx, scoped); err != nil {
		return err
	}
	return tx.Commit()
}

func openAISiwcConfigurationSQL(expression string) string {
	result := "'{}'::jsonb"
	for _, key := range []string{"model_mapping", "compact_model_mapping", "header_overrides", "protocol_rules"} {
		result += " || CASE WHEN " + expression + " ? '" + key + "' THEN jsonb_build_object('" + key + "', " + expression + " -> '" + key + "') ELSE '{}'::jsonb END"
	}
	return "(" + result + ")"
}

func mergeOpenAISiwcConfiguration(current, incoming map[string]any) map[string]any {
	merged := copyJSONMap(current)
	for key, value := range incoming {
		if service.IsOpenAISiwcConfigurationCredential(key) {
			merged[key] = value
		}
	}
	return merged
}

func tryOpenAIRegistrationLock(ctx context.Context, client *dbent.Client, clientID string) error {
	rows, err := client.QueryContext(ctx, "SELECT pg_try_advisory_xact_lock($1)", openAIRegistrationLockID(clientID))
	if err != nil {
		return err
	}
	defer rows.Close()
	var acquired bool
	if !rows.Next() {
		return errors.New("OpenAI registration lock result is unavailable")
	}
	if err := rows.Scan(&acquired); err != nil {
		return err
	}
	if !acquired {
		return infraerrors.Conflict("OPENAI_SIWC_REGISTRATION_BUSY", "SIWC registration is being updated; retry the account edit")
	}
	return rows.Err()
}

func lockOpenAIRegistrationForAccounts(ctx context.Context, client *dbent.Client, ids []int64, credentials map[string]any) error {
	if !needsOpenAIRegistrationGuard(service.PlatformOpenAI, credentials) {
		return nil
	}
	if client == nil {
		return errors.New("OpenAI registration transaction is unavailable")
	}
	clientID := stringValueForSIWC(credentials["client_id"])
	if err := tryOpenAIRegistrationLock(ctx, client, clientID); err != nil {
		return err
	}
	accounts, err := client.Account.Query().Where(dbaccount.IDIn(ids...), dbaccount.PlatformEQ(service.PlatformOpenAI)).Select(dbaccount.FieldID).All(ctx)
	if err != nil {
		return err
	}
	for _, account := range accounts {
		if err := validateOpenAIRegistrationWrite(ctx, client, account.ID, clientID); err != nil {
			return err
		}
	}
	return nil
}

// lockOpenAIRegistrationWrite must run before account row locks and in the same
// transaction as the write. Official shared Codex/Web clients retain their behavior.
func lockOpenAIRegistrationWrite(ctx context.Context, client *dbent.Client, accountID int64, credentials map[string]any) error {
	if !needsOpenAIRegistrationGuard(service.PlatformOpenAI, credentials) {
		return nil
	}
	clientID, _ := credentials["client_id"].(string)
	if err := tryOpenAIRegistrationLock(ctx, client, clientID); err != nil {
		return err
	}
	return validateOpenAIRegistrationWrite(ctx, client, accountID, clientID)
}

func validateOpenAIRegistrationWrite(ctx context.Context, client *dbent.Client, accountID int64, clientID string) error {
	exists, err := (&accountRepository{client: client}).HasOtherOpenAISiwcClientID(ctx, accountID, clientID)
	if err != nil {
		return err
	}
	if exists {
		return infraerrors.Conflict("OPENAI_SIWC_CLIENT_ID_OWNED", "client_id belongs to a separate SIWC account")
	}
	return nil
}

func (r *accountRepository) HasOtherOpenAISiwcClientID(ctx context.Context, accountID int64, clientID string) (bool, error) {
	return r.client.Account.Query().Where(dbaccount.PlatformEQ(service.PlatformOpenAI), dbaccount.IDNEQ(accountID), func(s *sql.Selector) {
		s.Where(sql.P(func(b *sql.Builder) {
			b.WriteString("BTRIM(credentials ->> 'client_id', ").Arg(openAIClientIDWhitespace).WriteString(") = ").Arg(strings.TrimSpace(clientID))
		}))
		s.Where(sql.ExprP(openAISiwcFlowSQL))
	}).Exist(ctx)
}

// HasOtherOpenAIClientID includes disabled and error accounts: registrations survive account availability changes.
func (r *accountRepository) HasOtherOpenAIClientID(ctx context.Context, accountID int64, clientID string) (bool, error) {
	return r.client.Account.Query().Where(dbaccount.PlatformEQ(service.PlatformOpenAI), dbaccount.IDNEQ(accountID), func(s *sql.Selector) {
		s.Where(sql.P(func(b *sql.Builder) {
			b.WriteString("BTRIM(credentials ->> 'client_id', ").Arg(openAIClientIDWhitespace).WriteString(") = ").Arg(strings.TrimSpace(clientID))
		}))
	}).Exist(ctx)
}

// UpdateOpenAISIWCCredentialsIfUnchanged serializes registration ownership across
// all accounts and publishes the credential update with scheduler invalidation.
func (r *accountRepository) UpdateOpenAISIWCCredentialsIfUnchanged(ctx context.Context, id int64, expected map[string]any, proxyID *int64, credentials map[string]any) (bool, error) {
	if r == nil || r.client == nil {
		return false, errors.New("SIWC transactional account repository is unavailable")
	}
	if credentials["oauth_flow"] != openai.SIWCFlow {
		return false, errors.New("SIWC credential flow is required")
	}
	clientID, _ := credentials["client_id"].(string)
	if !openai.ValidSIWCIssuedClientID(clientID) {
		return false, errors.New("issued SIWC client_id is required")
	}
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	client := tx.Client()
	if _, err := client.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1)", openAIRegistrationLockID(clientID)); err != nil {
		return false, err
	}
	// Order the write lock before row locks so batch deletion can finish first.
	if _, err := client.ExecContext(ctx, "LOCK TABLE accounts IN ROW EXCLUSIVE MODE"); err != nil {
		return false, err
	}
	current, err := client.Account.Query().Where(dbaccount.IDEQ(id)).ForUpdate().Only(ctx)
	if err != nil {
		if dbent.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	account := accountEntityToService(current)
	if !account.IsSIWCShadow() {
		return false, nil
	}
	if (proxyID == nil) != (account.ProxyID == nil) || proxyID != nil && *proxyID != *account.ProxyID {
		return false, nil
	}
	before, err := json.Marshal(normalizeJSONMap(expected))
	if err != nil {
		return false, err
	}
	actual, err := json.Marshal(normalizeJSONMap(account.Credentials))
	if err != nil {
		return false, err
	}
	if !bytes.Equal(before, actual) {
		return false, nil
	}
	revoking := service.ValidateSIWCShadowRevocationPermit(ctx, id, expected, credentials)
	if !revoking && stringValueForSIWC(credentials["siwc_authorization_status"]) == "revoked" {
		return false, errors.New("SIWC revocation requires an authorization permit")
	}
	if !revoking {
		parentRow, err := client.Account.Query().Where(dbaccount.IDEQ(*account.ParentAccountID)).ForUpdate().Only(ctx)
		if err != nil {
			if dbent.IsNotFound(err) {
				return false, infraerrors.Conflict("OPENAI_SIWC_PARENT_CHANGED", "SIWC shadow parent is unavailable")
			}
			return false, err
		}
		parentIdentity, err := service.SIWCShadowParentIdentity(accountEntityToService(parentRow))
		if err != nil {
			return false, infraerrors.Conflict("OPENAI_SIWC_PARENT_CHANGED", "SIWC shadow parent identity has changed").WithCause(err)
		}
		if stringValueForSIWC(credentials[service.SIWCShadowParentIdentityCredentialKey]) != parentIdentity {
			return false, infraerrors.Conflict("OPENAI_SIWC_PARENT_CHANGED", "SIWC shadow parent identity has changed")
		}
		if account.GetCredential(service.SIWCShadowParentIdentityCredentialKey) != parentIdentity || account.GetCredential("siwc_authorization_status") == "revoked" {
			if err := service.ValidateSIWCShadowReauthorizationPermit(ctx, id, parentRow.ID, parentIdentity); err != nil {
				return false, err
			}
		}
		transactionRepo := &accountRepository{client: client, sql: client}
		if err := service.ValidateOpenAISiwcClientIDOwnership(ctx, transactionRepo, id, clientID); err != nil {
			return false, err
		}
	}
	if storedClientID, _ := account.Credentials["client_id"].(string); storedClientID != clientID {
		return false, errors.New("SIWC account registration cannot be replaced")
	}
	if _, err := client.Account.UpdateOneID(id).SetCredentials(credentials).Save(ctx); err != nil {
		return false, err
	}
	if err := enqueueSchedulerOutbox(ctx, client, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	r.syncSchedulerAccountSnapshotDetached(ctx, id)
	return true, nil
}

// ListSIWCShadowsByParents reads child identities for a page of parent accounts.
func (r *accountRepository) ListSIWCShadowsByParents(ctx context.Context, parentIDs []int64) ([]*service.Account, error) {
	out := make([]*service.Account, 0, len(parentIDs))
	client := clientFromContext(ctx, r.client)
	for _, ids := range chunkPositiveInt64s(service.NormalizePositiveInt64IDs(parentIDs), accountRepoIDBatchChunkSize) {
		rows, err := client.Account.Query().Where(
			dbaccount.ParentAccountIDIn(ids...), dbaccount.DeletedAtIsNil(), openAISiwcShadowPredicate,
		).Select(dbaccount.FieldID, dbaccount.FieldParentAccountID, dbaccount.FieldPlatform,
			dbaccount.FieldType, dbaccount.FieldQuotaDimension, dbaccount.FieldUpstreamProtocol).All(ctx)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			account := accountEntityToService(row)
			account.Credentials = map[string]any{"oauth_flow": openai.SIWCFlow}
			out = append(out, account)
		}
	}
	return out, nil
}

// HasOpenAISiwcModelInventorySource distinguishes an intentionally empty SIWC
// group inventory from a group that has no SIWC directory source at all.
func (r *accountRepository) HasOpenAISiwcModelInventorySource(ctx context.Context, groupID *int64) (bool, error) {
	query := r.client.Account.Query().Where(dbaccount.DeletedAtIsNil(), formalAccountPredicate(), dbaccount.PlatformEQ(service.PlatformOpenAI), dbaccount.TypeEQ(service.AccountTypeOAuth), func(s *sql.Selector) { s.Where(sql.ExprP(openAISiwcFlowSQL)) })
	if groupID != nil {
		query = query.Where(dbaccount.HasAccountGroupsWith(dbaccountgroup.GroupIDEQ(*groupID)))
	}
	return query.Exist(ctx)
}

// BeginOpenAISiwcModelCatalogRefresh reserves an ordering revision under the
// database row lock, shared across application instances. The last successful
// directory remains intact while a new GET is pending or fails.
func (r *accountRepository) BeginOpenAISiwcModelCatalogRefresh(ctx context.Context, id int64, epoch string) (int64, error) {
	var revision int64
	err := r.WithLockedAccount(ctx, id, func(txCtx context.Context, current *service.Account) error {
		if service.ValidateOpenAISiwcInferenceAccount(current) != nil || epoch == "" || service.OpenAISiwcCredentialEpoch(current) != epoch {
			return nil
		}
		body, _ := json.Marshal(current.Extra[service.OpenAISiwcModelCatalogRevisionExtraKey])
		_ = json.Unmarshal(body, &revision)
		if revision < 0 || revision == int64(1<<63-1) {
			return errors.New("SIWC model catalog revision is invalid")
		}
		revision++
		return r.UpdateExtra(txCtx, id, map[string]any{service.OpenAISiwcModelCatalogRevisionExtraKey: revision})
	})
	return revision, err
}

// UpdateOpenAISiwcModelCatalogIfUnchanged publishes a directory only while its
// authoritative registration/identity/credential epoch still matches.
func (r *accountRepository) UpdateOpenAISiwcModelCatalogIfUnchanged(ctx context.Context, id int64, epoch string, snapshot service.OpenAISiwcModelCatalogSnapshot) (bool, error) {
	applied := false
	err := r.WithLockedAccount(ctx, id, func(txCtx context.Context, current *service.Account) error {
		if current == nil || service.ValidateOpenAISiwcInferenceAccount(current) != nil || epoch == "" || snapshot.CredentialEpoch != epoch || service.OpenAISiwcCredentialEpoch(current) != epoch {
			return nil
		}
		var revision int64
		body, _ := json.Marshal(current.Extra[service.OpenAISiwcModelCatalogRevisionExtraKey])
		if json.Unmarshal(body, &revision) != nil || revision <= 0 || snapshot.RefreshRevision != revision {
			return nil
		}
		if err := r.UpdateExtra(txCtx, id, map[string]any{service.OpenAISiwcModelCatalogExtraKey: snapshot}); err != nil {
			return err
		}
		applied = true
		return nil
	})
	return applied, err
}
