package repository

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestOpsErrorLogInsertDoesNotPersistRequestReplayFields(t *testing.T) {
	disallowedColumns := []string{
		"request_body",
		"request_headers",
		"request_body_truncated",
		"request_body_bytes",
		"is_retryable",
		"retry_count",
		"resolved_retry_id",
		"attempted_key_prefix",
		"deleted_key_owner_user_id",
		"deleted_key_name",
	}

	insertSQL := strings.ToLower(insertOpsErrorLogSQL)
	for _, column := range disallowedColumns {
		if strings.Contains(insertSQL, "\n  "+column+",") || strings.Contains(insertSQL, "\n  "+column+"\n") {
			t.Fatalf("ops error log insert still references dropped replay column %q", column)
		}
	}

	inputType := reflect.TypeOf(service.OpsInsertErrorLogInput{})
	disallowedFields := []string{
		"RequestBodyJSON",
		"RequestBodyTruncated",
		"RequestBodyBytes",
		"RequestHeadersJSON",
		"IsRetryable",
		"RetryCount",
		"ResolvedRetryID",
		"AttemptedKeyPrefix",
		"DeletedKeyOwnerUserID",
		"DeletedKeyName",
	}
	for _, field := range disallowedFields {
		if _, ok := inputType.FieldByName(field); ok {
			t.Fatalf("OpsInsertErrorLogInput still carries replay field %q", field)
		}
	}
}

func TestOpsErrorLogInsertColumnValueAndArgsCountsStayAligned(t *testing.T) {
	columns := countCommaSeparatedFieldsBetween(t, insertOpsErrorLogSQL, "INSERT INTO ops_error_logs (", ") VALUES (")
	values := countCommaSeparatedFieldsBetween(t, insertOpsErrorLogSQL, ") VALUES (", ")")
	args := len(opsInsertErrorLogArgs(&service.OpsInsertErrorLogInput{}))

	if columns != values {
		t.Fatalf("ops_error_logs insert has %d target columns but %d value expressions", columns, values)
	}
	if columns != args {
		t.Fatalf("ops_error_logs insert has %d target columns but %d args", columns, args)
	}
}

func countCommaSeparatedFieldsBetween(t *testing.T, s, start, end string) int {
	t.Helper()
	from := strings.Index(s, start)
	if from < 0 {
		t.Fatalf("start marker %q not found", start)
	}
	from += len(start)
	to := strings.Index(s[from:], end)
	if to < 0 {
		t.Fatalf("end marker %q not found", end)
	}
	section := s[from : from+to]
	count := 0
	for _, item := range strings.Split(section, ",") {
		if strings.TrimSpace(item) != "" {
			count++
		}
	}
	return count
}
