package repository

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
	"modernc.org/sqlite"
)

var (
	siwcSQLiteFunctionsOnce sync.Once
	siwcSQLiteFunctionsErr  error
)

func newSIWCSQLiteTestClient(t *testing.T) *dbent.Client {
	t.Helper()
	// SQLite executes the row filters against real in-memory rows. These shims
	// implement PostgreSQL scalar functions used by the account queries.
	siwcSQLiteFunctionsOnce.Do(func() {
		siwcSQLiteFunctionsErr = sqlite.RegisterScalarFunction("now", 0, func(_ *sqlite.FunctionContext, _ []driver.Value) (driver.Value, error) {
			return time.Now().UTC().Format(time.DateTime), nil
		})
		if siwcSQLiteFunctionsErr != nil {
			return
		}
		siwcSQLiteFunctionsErr = sqlite.RegisterDeterministicScalarFunction("btrim", 2, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			if args[0] == nil || args[1] == nil {
				return nil, nil
			}
			value, valueOK := args[0].(string)
			characters, charactersOK := args[1].(string)
			if !valueOK || !charactersOK {
				return nil, fmt.Errorf("BTRIM test fixture requires text arguments")
			}
			return strings.Trim(value, characters), nil
		})
		if siwcSQLiteFunctionsErr != nil {
			return
		}
		siwcSQLiteFunctionsErr = sqlite.RegisterDeterministicScalarFunction("translate", 3, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			if args[0] == nil || args[1] == nil || args[2] == nil {
				return nil, nil
			}
			value, valueOK := args[0].(string)
			from, fromOK := args[1].(string)
			to, toOK := args[2].(string)
			if !valueOK || !fromOK || !toOK {
				return nil, fmt.Errorf("TRANSLATE test fixture requires text arguments")
			}
			source, target := []rune(from), []rune(to)
			return strings.Map(func(ch rune) rune {
				for i, candidate := range source {
					if ch == candidate {
						if i < len(target) {
							return target[i]
						}
						return -1
					}
				}
				return ch
			}, value), nil
		})
	})
	require.NoError(t, siwcSQLiteFunctionsErr)
	return newSecuritySecretTestClient(t)
}

type siwcWhitespaceArgument struct{}

func (siwcWhitespaceArgument) Match(value driver.Value) bool {
	characters, ok := value.(string)
	if !ok {
		return false
	}
	for _, ch := range characters {
		if !unicode.IsSpace(ch) {
			return false
		}
	}
	const spaces = " \t\n\r\v\f\u0085\u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000"
	return strings.Trim(spaces+"issued-client-27"+spaces, characters) == "issued-client-27"
}

// SQL mocks verify transaction and lock ordering; they do not execute PostgreSQL
// JSONB expressions or simulate PostgreSQL's concurrent lock manager.
func newSIWCRepositoryMock(t *testing.T) (*accountRepository, sqlmock.Sqlmock, map[string][]string) {
	t.Helper()
	queries := make(map[string][]string)
	matcher := sqlmock.QueryMatcherFunc(func(expected, actual string) error {
		if strings.HasPrefix(expected, "capture:") {
			queries[expected] = append(queries[expected], actual)
			return nil
		}
		return sqlmock.QueryMatcherRegexp.Match(expected, actual)
	})
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(matcher))
	require.NoError(t, err)
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() {
		require.NoError(t, mock.ExpectationsWereMet())
		_ = client.Close()
		_ = db.Close()
	})
	return newAccountRepositoryWithSQL(client, db, nil), mock, queries
}

func siwcTestJSON(t *testing.T, value any) string {
	t.Helper()
	payload, err := json.Marshal(value)
	require.NoError(t, err)
	return string(payload)
}

func siwcTestAccountRows(t *testing.T, id int64, credentials map[string]any, schedulable ...bool) *sqlmock.Rows {
	t.Helper()
	enabled := false
	if len(schedulable) > 0 {
		enabled = schedulable[0]
	}
	return sqlmock.NewRows([]string{"id", "name", "platform", "type", "credentials", "extra", "status", "schedulable", "updated_at"}).
		AddRow(id, "siwc-account", service.PlatformOpenAI, service.AccountTypeOAuth, siwcTestJSON(t, credentials), `{}`, service.StatusActive, enabled, time.Date(2026, time.November, 28, 12, 0, 0, 0, time.UTC))
}

func expectSIWCTryLock(mock sqlmock.Sqlmock, acquired bool, clientIDs ...string) {
	clientID := "issued-client-27"
	if len(clientIDs) > 0 {
		clientID = clientIDs[0]
	}
	mock.ExpectQuery(regexp.QuoteMeta("SELECT pg_try_advisory_xact_lock($1)")).
		WithArgs(openAIRegistrationLockID(clientID)).
		WillReturnRows(sqlmock.NewRows([]string{"acquired"}).AddRow(acquired))
}

func expectSIWCOwnershipCheck(mock sqlmock.Sqlmock, id int64, clientID string, owned bool) {
	rows := sqlmock.NewRows([]string{"id"})
	if owned {
		rows.AddRow(int64(99))
	}
	mock.ExpectQuery("capture:ordinary-owner").
		WithArgs(service.PlatformOpenAI, id, siwcWhitespaceArgument{}, clientID).
		WillReturnRows(rows)
}

func expectSIWCTargetGuard(mock sqlmock.Sqlmock, id int64, clientID string, owned bool) {
	expectSIWCTryLock(mock, true, clientID)
	mock.ExpectQuery(`(?s)SELECT .* FROM "accounts" .*`).
		WithArgs(id, service.PlatformOpenAI).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(id))
	expectSIWCOwnershipCheck(mock, id, clientID, owned)
}

func assertSIWCFlowSQL(t *testing.T, query string) {
	t.Helper()
	flow := regexp.MustCompile(`TRANSLATE\(BTRIM\(COALESCE\(credentials ->> 'oauth_flow',\s*''\), '([^']*)'\), 'ABCDEFGHIJKLMNOPQRSTUVWXYZ', 'abcdefghijklmnopqrstuvwxyz'\) = 'siwc'`).FindStringSubmatch(query)
	require.Len(t, flow, 2, "SIWC SQL predicates must normalize the saved flow marker")
	require.True(t, (siwcWhitespaceArgument{}).Match(flow[1]), "flow trimming must cover all Go whitespace characters")
}

func assertSIWCOwnershipQuery(t *testing.T, query string, siwcOnly bool) {
	t.Helper()
	if siwcOnly {
		assertSIWCFlowSQL(t, query)
	}
	query = strings.Join(strings.Fields(query), " ")
	require.Contains(t, query, `FROM "accounts"`)
	require.Contains(t, query, `"platform" =`)
	require.Contains(t, query, `"id" <>`)
	require.Contains(t, query, "BTRIM(credentials ->> 'client_id', $3) = $4")
	require.NotContains(t, query, "?", "PostgreSQL placeholders must be numbered by the SQL builder")
	require.Contains(t, query, "deleted_at")
	require.NotContains(t, query, "status")
	if !siwcOnly {
		require.NotContains(t, query, "oauth_flow")
	}
}

func TestAccountRepositorySIWCUpdatePreservesLatestManagedCredentials(t *testing.T) {
	for _, scenario := range []string{"registration", "refresh rotation", "revocation"} {
		t.Run(scenario, func(t *testing.T) {
			repo, mock, queries := newSIWCRepositoryMock(t)
			incoming := map[string]any{
				"oauth_flow": "siwc", "client_id": "issued-client-27", "access_token": "old-access", "refresh_token": "old-refresh",
				"id_token": "old-id", "authorized_email": "old@example.com",
				"model_mapping":         map[string]any{"public": "edited-model"},
				"compact_model_mapping": map[string]any{"public": "edited-compact"},
				"header_overrides":      map[string]any{"X-Test": "edited"}, "protocol_rules": []any{"edited-rule"},
			}
			current := map[string]any{
				"oauth_flow": "siwc", "client_id": "issued-client-27", "access_token": "current-access", "refresh_token": "rotated-refresh",
				"id_token": "current-id", "authorized_email": "verified@example.com", "subject": "verified-subject",
				"model_mapping": map[string]any{"public": "previous-model"},
			}
			if scenario == "registration" {
				for _, key := range []string{"client_id", "access_token", "refresh_token", "id_token", "authorized_email"} {
					delete(incoming, key)
				}
			}
			if scenario == "revocation" {
				for _, key := range []string{"client_id", "access_token", "refresh_token", "id_token", "authorized_email", "subject"} {
					delete(current, key)
				}
			}
			want := make(map[string]any)
			for key, value := range current {
				want[key] = value
			}
			for _, key := range []string{"model_mapping", "compact_model_mapping", "header_overrides", "protocol_rules"} {
				want[key] = incoming[key]
			}
			originalIncoming := siwcTestJSON(t, incoming)
			originalCurrent := siwcTestJSON(t, current)
			mock.ExpectBegin()
			if scenario != "registration" {
				expectSIWCTryLock(mock, true)
				expectSIWCOwnershipCheck(mock, 27, "issued-client-27", false)
			}
			mock.ExpectQuery(`(?s)SELECT .* FROM "accounts" .*FOR UPDATE`).
				WillReturnRows(siwcTestAccountRows(t, 27, current))
			mock.ExpectQuery(`(?s)SELECT .*FROM accounts.*FOR NO KEY UPDATE`).
				WithArgs(int64(27), service.PlatformOpenAI, service.AccountTypeOAuth, siwcTestJSON(t, want), nil).
				WillReturnRows(sqlmock.NewRows([]string{"identity", "ollama_identity", "proxy_identity", "enabled", "rate_enabled", "snapshot", "ollama_session", "ollama_auto", "ollama_snapshot", "opencode_identity", "opencode_auto", "opencode_snapshot", "grok_models", "model_metadata", "group_enabled", "extra"}).
					AddRow(true, false, true, nil, nil, nil, nil, nil, nil, false, nil, nil, nil, nil, nil, nil))
			mutations := 0
			repo.client.Account.Use(func(next dbent.Mutator) dbent.Mutator {
				return dbent.MutateFunc(func(ctx context.Context, mutation dbent.Mutation) (dbent.Value, error) {
					credentials, ok := mutation.(*dbent.AccountMutation).Credentials()
					require.True(t, ok)
					require.Equal(t, want, credentials)
					mutations++
					return next.Mutate(ctx, mutation)
				})
			})
			mock.ExpectExec(`(?s)UPDATE "accounts" SET .*`).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectQuery(`(?s)SELECT .* FROM "accounts" WHERE "id" = \$1`).
				WithArgs(int64(27)).WillReturnRows(siwcTestAccountRows(t, 27, want))
			mock.ExpectExec("INSERT INTO scheduler_outbox").WillReturnResult(sqlmock.NewResult(1, 1))
			mock.ExpectCommit()
			account := &service.Account{
				ID: 27, Name: "siwc-account", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
				Status: service.StatusActive, Concurrency: 1, Priority: 1, Schedulable: true, Credentials: incoming,
			}
			require.NoError(t, repo.Update(context.Background(), account))
			require.Equal(t, 1, mutations)
			require.Equal(t, want, account.Credentials, "the returned account must expose the locked row's credential state")
			require.False(t, account.Schedulable)
			require.False(t, account.UpdatedAt.IsZero())
			require.Equal(t, originalIncoming, siwcTestJSON(t, incoming))
			require.Equal(t, originalCurrent, siwcTestJSON(t, current))
			for _, query := range queries["capture:ordinary-owner"] {
				assertSIWCOwnershipQuery(t, query, true)
			}
		})
	}
}

type siwcJSONArgument struct{ value map[string]any }

func (a siwcJSONArgument) Match(value driver.Value) bool {
	var payload []byte
	switch value := value.(type) {
	case string:
		payload = []byte(value)
	case []byte:
		payload = value
	default:
		return false
	}
	var got, want any
	encoded, err := json.Marshal(a.value)
	return err == nil && json.Unmarshal(payload, &got) == nil && json.Unmarshal(encoded, &want) == nil && reflect.DeepEqual(got, want)
}

func assertSIWCConfigurationSQL(t *testing.T, query string) {
	t.Helper()
	assertSIWCFlowSQL(t, query)
	query = strings.Join(strings.Fields(query), " ")
	require.Contains(t, query, "UPDATE accounts")
	require.Contains(t, query, "WHEN platform = 'openai' AND TRANSLATE(BTRIM(COALESCE(credentials ->> 'oauth_flow'")
	guard := "THEN COALESCE(credentials, '{}'::jsonb) || "
	start := strings.Index(query, guard)
	require.NotEqual(t, -1, start, "SIWC updates must merge into the current database row")
	rest := query[start+len(guard):]
	require.True(t, strings.HasPrefix(rest, "("))
	depth, end := 0, -1
	for i, ch := range rest {
		if ch == '(' {
			depth++
		}
		if ch == ')' {
			depth--
			if depth == 0 {
				end = i + 1
				break
			}
		}
	}
	require.Positive(t, end)
	projection := rest[:end]
	matches := regexp.MustCompile(`jsonb_build_object\('([^']+)', \$1::jsonb -> '([^']+)'\)`).FindAllStringSubmatch(projection, -1)
	var keys []string
	for _, match := range matches {
		require.Equal(t, match[1], match[2])
		keys = append(keys, match[1])
		require.Contains(t, projection, "$1::jsonb ? '"+match[1]+"'")
	}
	require.ElementsMatch(t, []string{"model_mapping", "compact_model_mapping", "header_overrides", "protocol_rules"}, keys)
	require.Equal(t, 8, strings.Count(projection, "$1::jsonb"), "incoming credentials may only be referenced by the four guarded configuration projections")
	for _, key := range []string{"client_id", "access_token", "refresh_token", "id_token", "authorized_email", "oauth_flow"} {
		require.NotContains(t, projection, key)
	}
}

func TestAccountRepositorySIWCCredentialSQLPreservesManagedState(t *testing.T) {
	for _, operation := range []string{"update credentials", "bulk merge", "bulk replace"} {
		t.Run(operation, func(t *testing.T) {
			repo, mock, queries := newSIWCRepositoryMock(t)
			incoming := map[string]any{
				"oauth_flow": "siwc", "client_id": "issued-client-27", "refresh_token": "stale-refresh", "id_token": "stale-id",
				"access_token": "stale-access", "authorized_email": "stale@example.com",
				"model_mapping": map[string]any{"public": "edited-model"}, "header_overrides": map[string]any{},
			}
			mock.ExpectBegin()
			expectSIWCTargetGuard(mock, 27, "issued-client-27", false)
			update := mock.ExpectExec("capture:configuration")
			if operation == "update credentials" {
				update.WithArgs(siwcJSONArgument{incoming}, int64(27))
			} else {
				update.WithArgs(siwcJSONArgument{incoming}, "{27}")
			}
			update.WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectExec("INSERT INTO scheduler_outbox").WillReturnResult(sqlmock.NewResult(1, 1))
			mock.ExpectCommit()
			if operation == "update credentials" {
				require.NoError(t, repo.UpdateCredentials(context.Background(), 27, incoming))
			} else {
				count, err := repo.BulkUpdate(context.Background(), []int64{27}, service.AccountBulkUpdate{Credentials: incoming, ReplaceCredentials: operation == "bulk replace"})
				require.NoError(t, err)
				require.EqualValues(t, 1, count)
			}
			require.Len(t, queries["capture:configuration"], 1)
			assertSIWCConfigurationSQL(t, queries["capture:configuration"][0])
			for _, query := range queries["capture:ordinary-owner"] {
				assertSIWCOwnershipQuery(t, query, true)
			}
		})
	}
}

func siwcOrdinaryWrite(repo *accountRepository, operation string) error {
	account := &service.Account{
		Name: "ordinary-account", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
		Status: service.StatusActive, Concurrency: 1, Credentials: map[string]any{"client_id": "issued-client-27"},
	}
	switch operation {
	case "create":
		return repo.Create(context.Background(), account)
	case "create with groups":
		return repo.CreateWithAccountGroups(context.Background(), account, nil)
	case "update":
		account.ID = 27
		return repo.Update(context.Background(), account)
	case "update credentials":
		return repo.UpdateCredentials(context.Background(), 27, account.Credentials)
	case "bulk":
		_, err := repo.BulkUpdate(context.Background(), []int64{27}, service.AccountBulkUpdate{Credentials: account.Credentials})
		return err
	default:
		return fmt.Errorf("unknown test operation: %s", operation)
	}
}

func TestAccountRepositoryRejectsUnauthorizedSIWCCreation(t *testing.T) {
	ctx := context.Background()
	repo := &accountRepository{}
	for _, scenario := range []struct {
		name        string
		accountType string
		credentials map[string]any
	}{
		{name: "pending authorization", accountType: service.AccountTypeOAuth, credentials: map[string]any{"oauth_flow": "siwc"}},
		{name: "unexpected type", accountType: service.AccountTypeAPIKey, credentials: map[string]any{"oauth_flow": " SiWC "}},
		{name: "forged verification", accountType: service.AccountTypeOAuth, credentials: map[string]any{
			"oauth_flow": "siwc", "siwc_authorization_status": "authorized", "client_id": "fixture-issued-client",
			"ext_agent_host_id": "fixture-host", "verified_issuer": openai.SIWCIssuer, "verified_subject": "fixture-subject",
			"scope": openai.SIWCScopes, "access_token": "fixture-access", "refresh_token": "fixture-refresh",
		}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			account := &service.Account{Platform: service.PlatformOpenAI, Type: scenario.accountType, Credentials: scenario.credentials}
			original := siwcTestJSON(t, account.Credentials)
			require.ErrorIs(t, repo.Create(ctx, account), service.ErrOpenAISiwcCreationAuthorizationRequired)
			require.ErrorIs(t, repo.CreateWithAccountGroups(ctx, account, nil), service.ErrOpenAISiwcCreationAuthorizationRequired)
			require.ErrorIs(t, createAccountRecord(ctx, nil, account), service.ErrOpenAISiwcCreationAuthorizationRequired)
			require.Zero(t, account.ID)
			require.Equal(t, original, siwcTestJSON(t, account.Credentials))
		})
	}
}

func TestAccountRepositorySIWCOwnershipGuardsOrdinaryWrites(t *testing.T) {
	for _, operation := range []string{"create", "create with groups", "update", "update credentials", "bulk"} {
		for _, busy := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/busy=%t", operation, busy), func(t *testing.T) {
				repo, mock, queries := newSIWCRepositoryMock(t)
				mock.ExpectBegin()
				if busy {
					expectSIWCTryLock(mock, false)
				} else if operation == "update credentials" || operation == "bulk" {
					expectSIWCTargetGuard(mock, 27, "issued-client-27", true)
				} else {
					expectSIWCTryLock(mock, true)
					id := int64(27)
					if strings.HasPrefix(operation, "create") {
						id = 0
					}
					expectSIWCOwnershipCheck(mock, id, "issued-client-27", true)
				}
				// Ordered expectations require an immediate rollback, without a
				// blocking advisory lock, row lock, account write, or outbox write.
				mock.ExpectRollback()
				err := siwcOrdinaryWrite(repo, operation)
				require.Error(t, err)
				if busy {
					require.Equal(t, "OPENAI_SIWC_REGISTRATION_BUSY", infraerrors.Reason(err))
				} else {
					require.Equal(t, "OPENAI_SIWC_CLIENT_ID_OWNED", infraerrors.Reason(err))
				}
				for _, query := range queries["capture:ordinary-owner"] {
					assertSIWCOwnershipQuery(t, query, true)
				}
			})
		}
	}
}

func TestAccountRepositorySIWCRegistrationBusyInsideLockedAccount(t *testing.T) {
	repo, mock, _ := newSIWCRepositoryMock(t)
	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)SELECT .* FROM "accounts" .*FOR UPDATE`).WillReturnRows(siwcTestAccountRows(t, 27, map[string]any{"client_id": "issued-client-27"}))
	mock.ExpectQuery(`(?s)SELECT .* FROM "account_groups" .*`).WithArgs(int64(27)).
		WillReturnRows(sqlmock.NewRows([]string{"account_id", "group_id"}))
	expectSIWCTryLock(mock, false)
	mock.ExpectRollback()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := repo.WithLockedAccount(ctx, 27, func(txCtx context.Context, _ *service.Account) error {
		return repo.UpdateCredentials(txCtx, 27, map[string]any{"client_id": "issued-client-27"})
	})
	require.Equal(t, "OPENAI_SIWC_REGISTRATION_BUSY", infraerrors.Reason(err))
	require.NoError(t, ctx.Err(), "the busy path must return without waiting for the context deadline")
}

func TestAccountRepositorySIWCRegistrationChecksAllOwnersUnderLock(t *testing.T) {
	for _, tc := range []struct {
		name       string
		ownerFound bool
	}{
		{name: "client ID already in use", ownerFound: true},
		{name: "first assignment rejected"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, mock, queries := newSIWCRepositoryMock(t)
			parentID := int64(19)
			parentCredentials := map[string]any{"access_token": "opaque-parent-token"}
			service.RecordOpenAIAuthorizedIdentity(parentCredentials, "synthetic@example.test")
			identity, err := service.SIWCShadowParentIdentity(&service.Account{ID: parentID, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Credentials: parentCredentials})
			require.NoError(t, err)
			current := map[string]any{"oauth_flow": "siwc", "client_id": "", service.SIWCShadowParentIdentityCredentialKey: identity}
			mock.ExpectBegin()
			mock.ExpectExec(regexp.QuoteMeta("SELECT pg_advisory_xact_lock($1)")).
				WithArgs(openAIRegistrationLockID("issued-client-27")).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectExec("LOCK TABLE accounts IN ROW EXCLUSIVE MODE").WillReturnResult(sqlmock.NewResult(0, 0))
			shadow := sqlmock.NewRows([]string{"id", "platform", "type", "credentials", "parent_account_id", "upstream_protocol", "quota_dimension"}).
				AddRow(int64(27), service.PlatformOpenAI, service.AccountTypeOAuth, siwcTestJSON(t, current), parentID, service.UpstreamProtocolSIWC, service.QuotaDimensionGlobal)
			mock.ExpectQuery(`(?s)SELECT .* FROM "accounts" .*FOR UPDATE`).WithArgs(int64(27)).WillReturnRows(shadow)
			mock.ExpectQuery(`(?s)SELECT .* FROM "accounts" .*FOR UPDATE`).WithArgs(parentID).WillReturnRows(siwcTestAccountRows(t, parentID, parentCredentials))
			owners := sqlmock.NewRows([]string{"id"})
			if tc.ownerFound {
				owners.AddRow(int64(99))
			}
			mock.ExpectQuery("capture:all-owner").WithArgs(service.PlatformOpenAI, int64(27), siwcWhitespaceArgument{}, "issued-client-27").
				WillReturnRows(owners)
			mock.ExpectRollback()

			updated, err := repo.UpdateOpenAISIWCCredentialsIfUnchanged(context.Background(), 27, current, nil, map[string]any{"oauth_flow": "siwc", "client_id": "issued-client-27", service.SIWCShadowParentIdentityCredentialKey: identity})
			require.False(t, updated)
			if tc.ownerFound {
				require.Equal(t, "OPENAI_SIWC_CLIENT_ID_IN_USE", infraerrors.Reason(err))
			} else {
				require.EqualError(t, err, "SIWC account registration cannot be replaced")
			}
			require.Len(t, queries["capture:all-owner"], 1)
			assertSIWCOwnershipQuery(t, queries["capture:all-owner"][0], false)
		})
	}
}

func TestAccountRepositorySIWCShadowRequiresVerifiedCreationPermit(t *testing.T) {
	repo, mock, _ := newSIWCRepositoryMock(t)
	parentID := int64(19)
	parentCredentials := map[string]any{"access_token": "opaque-parent-token"}
	service.RecordOpenAIAuthorizedIdentity(parentCredentials, "synthetic@example.test")
	identity, err := service.SIWCShadowParentIdentity(&service.Account{ID: parentID, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Credentials: parentCredentials})
	require.NoError(t, err)
	shadow := &service.Account{Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, ParentAccountID: &parentID,
		UpstreamProtocol: service.UpstreamProtocolSIWC, QuotaDimension: service.QuotaDimensionGlobal,
		Credentials: map[string]any{"oauth_flow": "siwc", "client_id": "issued-client-27", service.SIWCShadowParentIdentityCredentialKey: identity},
	}
	ctx := context.Background()
	require.ErrorIs(t, repo.CreateShadowWithAccountGroups(ctx, parentID+1, shadow, nil), service.ErrOpenAISiwcCreationAuthorizationRequired)
	require.ErrorIs(t, repo.Create(ctx, shadow), service.ErrOpenAISiwcCreationAuthorizationRequired)
	require.ErrorIs(t, repo.CreateWithAccountGroups(ctx, shadow, nil), service.ErrOpenAISiwcCreationAuthorizationRequired)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("SELECT pg_advisory_xact_lock($1)")).
		WithArgs(openAIRegistrationLockID("issued-client-27")).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("LOCK TABLE accounts IN ROW EXCLUSIVE MODE").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`(?s)SELECT .* FROM "accounts" .*FOR UPDATE`).WithArgs(parentID).WillReturnRows(siwcTestAccountRows(t, parentID, parentCredentials))
	mock.ExpectRollback()
	require.ErrorIs(t, repo.CreateShadowWithAccountGroups(ctx, parentID, shadow, nil), service.ErrOpenAISiwcCreationAuthorizationRequired)
	require.Zero(t, shadow.ID)
}

func TestAccountRepositorySIWCOwnershipIncludesInactiveCodexAndWebAccounts(t *testing.T) {
	for _, accountType := range []string{service.AccountTypeOAuth, service.AccountTypeWeb} {
		for _, status := range []string{service.StatusActive, service.StatusDisabled, service.StatusError} {
			t.Run(accountType+"/"+status, func(t *testing.T) {
				ctx := context.Background()
				client := newSIWCSQLiteTestClient(t)
				repo := newAccountRepositoryWithSQL(client, nil, nil)
				owner, err := client.Account.Create().SetName("client-owner").SetPlatform(service.PlatformOpenAI).SetType(accountType).
					SetStatus(status).SetCredentials(map[string]any{"client_id": " \t\u00a0\u3000issued-client-27\r\n\u0085\u202f "}).SetExtra(map[string]any{}).Save(ctx)
				require.NoError(t, err)
				require.Equal(t, "OPENAI_SIWC_CLIENT_ID_IN_USE", infraerrors.Reason(service.ValidateOpenAISiwcClientIDOwnership(ctx, repo, owner.ID+1, "issued-client-27")))
				owned, err := repo.HasOtherOpenAIClientID(ctx, owner.ID, "issued-client-27")
				require.NoError(t, err)
				require.False(t, owned, "an account's own registration is allowed")
				require.NoError(t, client.Account.UpdateOneID(owner.ID).SetDeletedAt(time.Now()).Exec(ctx))
				owned, err = repo.HasOtherOpenAIClientID(ctx, owner.ID+1, "issued-client-27")
				require.NoError(t, err)
				require.False(t, owned, "deleted accounts release their client ID")
			})
		}
	}
}

func TestAccountRepositorySIWCCustomClientsRemainShareableOutsideSIWC(t *testing.T) {
	repo, mock, queries := newSIWCRepositoryMock(t)
	ids := make(map[int64]bool)
	for i, accountType := range []string{service.AccountTypeOAuth, service.AccountTypeWeb} {
		id := int64(41 + i)
		mock.ExpectBegin()
		expectSIWCTryLock(mock, true, "shared-fixed-client")
		expectSIWCOwnershipCheck(mock, 0, "shared-fixed-client", false)
		mock.ExpectQuery(`(?s)INSERT INTO "accounts" .*`).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(id))
		mock.ExpectExec("INSERT INTO scheduler_outbox").WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()
		account := &service.Account{Name: "shared-custom-client", Platform: service.PlatformOpenAI, Type: accountType,
			Status: service.StatusActive, Concurrency: 1, Credentials: map[string]any{"client_id": "shared-fixed-client"}}
		require.NoError(t, repo.Create(context.Background(), account))
		ids[account.ID] = true
	}
	require.Len(t, ids, 2)
	require.Len(t, queries["capture:ordinary-owner"], 2)
	for _, query := range queries["capture:ordinary-owner"] {
		assertSIWCOwnershipQuery(t, query, true)
	}
}

func TestAccountRepositorySIWCFlowSQLMatchesAccountClassification(t *testing.T) {
	for _, tc := range []struct {
		name string
		flow string
		siwc bool
	}{
		{name: "canonical", flow: "siwc", siwc: true},
		{name: "mixed case", flow: "SiWC", siwc: true},
		{name: "Unicode whitespace", flow: "\t\u00a0\u1680\u2000\u202f\u3000SiWC\r\n\u0085", siwc: true},
		{name: "Unicode long s", flow: "ſiwc"},
		{name: "Codex", flow: "codex"},
		{name: "missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			client := newSIWCSQLiteTestClient(t)
			credentials := map[string]any{}
			if tc.flow != "" {
				credentials["oauth_flow"] = tc.flow
			}
			account, err := client.Account.Create().SetName("flow-classification").SetPlatform(service.PlatformOpenAI).
				SetType(service.AccountTypeOAuth).SetStatus(service.StatusActive).SetCredentials(credentials).SetExtra(map[string]any{}).Save(ctx)
			require.NoError(t, err)
			require.Equal(t, tc.siwc, accountEntityToService(account).IsOpenAISiwc())
			rows, err := client.QueryContext(ctx, "SELECT "+openAISiwcFlowSQL+" FROM accounts WHERE id = $1", account.ID)
			require.NoError(t, err)
			defer rows.Close()
			require.True(t, rows.Next())
			var classified bool
			require.NoError(t, rows.Scan(&classified))
			require.NoError(t, rows.Err())
			require.Equal(t, tc.siwc, classified)
		})
	}
}

func TestAccountRepositorySIWCOfficialClientsRemainShareable(t *testing.T) {
	for name, clientID := range map[string]string{"codex": openai.ClientID, "web": openai.WebOAuthClientID, "chatgpt web": openai.ChatGPTWebOAuthClientID, "excel web": openai.ExcelWebOAuthClientID} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			client := newSIWCSQLiteTestClient(t)
			repo := newAccountRepositoryWithSQL(client, nil, nil)
			ids := make(map[int64]bool)
			for _, accountType := range []string{service.AccountTypeOAuth, service.AccountTypeWeb} {
				account := &service.Account{Name: "shared-official-client", Platform: service.PlatformOpenAI, Type: accountType,
					Status: service.StatusActive, Concurrency: 1, Credentials: map[string]any{"client_id": clientID}}
				require.NoError(t, repo.Create(ctx, account))
				require.Positive(t, account.ID)
				ids[account.ID] = true
			}
			require.Len(t, ids, 2)
		})
	}
}
