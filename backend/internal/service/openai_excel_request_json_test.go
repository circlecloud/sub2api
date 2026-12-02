package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestExcelDecodeRequestJSONPreservesNumbers(t *testing.T) {
	var value map[string]any
	body := []byte(`{"integer":9007199254740993,"history":{"integer":9223372036854775807},"fraction":1.234567890123456789}`)
	require.NoError(t, decodeExcelRequestJSON(body, &value))
	require.Equal(t, json.Number("9007199254740993"), value["integer"])
	require.Equal(t, json.Number("9223372036854775807"), value["history"].(map[string]any)["integer"])
	require.Equal(t, json.Number("1.234567890123456789"), value["fraction"])
	encoded, err := json.Marshal(value)
	require.NoError(t, err)
	require.Contains(t, string(encoded), "9007199254740993")
	require.Contains(t, string(encoded), "9223372036854775807")
	require.Contains(t, string(encoded), "1.234567890123456789")
}

func TestExcelDecodeRequestJSONRejectsTrailingValues(t *testing.T) {
	for _, body := range []string{`{} {}`, `{} null`, `{} trailing`, `{"n":NaN}`, `{"n":Infinity}`} {
		var value map[string]any
		require.Error(t, decodeExcelRequestJSON([]byte(body), &value), body)
	}
	var value map[string]any
	require.NoError(t, decodeExcelRequestJSON([]byte("{} \n\t"), &value))
}

func TestExcelRequestHistoryNumberIdentity(t *testing.T) {
	ctx := context.WithValue(context.Background(), excelIdentityContextKey{}, excelIdentity{11, 12})
	account := excelTestAccount()
	var previousScope string
	for _, number := range []string{"9007199254740992", "9007199254740993"} {
		var body map[string]any
		require.NoError(t, decodeExcelRequestJSON([]byte(`{"model":"gpt-5.6-sol","input":[{"role":"user","content":[{"type":"input_text","text":"hello","historical_number":`+number+`}]}]}`), &body))
		scope, _, _, err := excelSessionScope(ctx, account, body, body["input"])
		require.NoError(t, err)
		if previousScope != "" {
			require.NotEqual(t, previousScope, scope, "distinct history numbers must not collide through float64")
		}
		previousScope = scope
	}
}
