package migrate

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUsageLogsTableColumnReferences(t *testing.T) {
	require.Equal(t, "usage_logs", UsageLogsTable.Name)
	require.Len(t, UsageLogsTable.PrimaryKey, 1)
	require.Equal(t, "id", UsageLogsTable.PrimaryKey[0].Name)

	foreignKeys := []struct {
		symbol, column, refTable string
	}{
		{"usage_logs_api_keys_usage_logs", "api_key_id", "api_keys"},
		{"usage_logs_accounts_usage_logs", "account_id", "accounts"},
		{"usage_logs_groups_usage_logs", "group_id", "groups"},
		{"usage_logs_users_usage_logs", "user_id", "users"},
		{"usage_logs_user_subscriptions_usage_logs", "subscription_id", "user_subscriptions"},
	}
	require.Len(t, UsageLogsTable.ForeignKeys, len(foreignKeys))
	for _, tc := range foreignKeys {
		t.Run("foreign key/"+tc.column, func(t *testing.T) {
			fk := findForeignKeyBySymbol(t, UsageLogsTable, tc.symbol)
			require.NotNil(t, fk)
			require.Len(t, fk.Columns, 1)
			require.Equal(t, tc.column, fk.Columns[0].Name)
			require.NotNil(t, fk.RefTable)
			require.Equal(t, tc.refTable, fk.RefTable.Name)
			require.Len(t, fk.RefColumns, 1)
			require.Equal(t, "id", fk.RefColumns[0].Name)
		})
	}

	indexes := []struct {
		name    string
		columns []string
	}{
		{"usagelog_user_id", []string{"user_id"}},
		{"usagelog_api_key_id", []string{"api_key_id"}},
		{"usagelog_account_id", []string{"account_id"}},
		{"usagelog_group_id", []string{"group_id"}},
		{"usagelog_subscription_id", []string{"subscription_id"}},
		{"usagelog_created_at", []string{"created_at"}},
		{"usagelog_model", []string{"model"}},
		{"usagelog_requested_model", []string{"requested_model"}},
		{"usagelog_request_id", []string{"request_id"}},
		{"usagelog_user_id_created_at", []string{"user_id", "created_at"}},
		{"usagelog_api_key_id_created_at", []string{"api_key_id", "created_at"}},
		{"usagelog_group_id_created_at", []string{"group_id", "created_at"}},
	}
	require.Len(t, UsageLogsTable.Indexes, len(indexes))
	for _, tc := range indexes {
		t.Run("index/"+tc.name, func(t *testing.T) {
			index := findIndexByName(t, UsageLogsTable, tc.name)
			require.NotNil(t, index)
			require.False(t, index.Unique)
			columns := make([]string, len(index.Columns))
			for i, column := range index.Columns {
				columns[i] = column.Name
			}
			require.Equal(t, tc.columns, columns)
		})
	}
}
