package repository

import (
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestBuildOpsErrorLogsWhere_QueryUsesQualifiedColumns(t *testing.T) {
	filter := &service.OpsErrorLogFilter{
		Query: "ACCESS_DENIED",
	}

	where, args := buildOpsErrorLogsWhere(filter)
	if where == "" {
		t.Fatalf("where should not be empty")
	}
	if len(args) != 1 {
		t.Fatalf("args len = %d, want 1", len(args))
	}
	if !strings.Contains(where, "e.request_id ILIKE $") {
		t.Fatalf("where should include qualified request_id condition: %s", where)
	}
	if !strings.Contains(where, "e.client_request_id ILIKE $") {
		t.Fatalf("where should include qualified client_request_id condition: %s", where)
	}
	if !strings.Contains(where, "e.error_message ILIKE $") {
		t.Fatalf("where should include qualified error_message condition: %s", where)
	}
}

func TestBuildOpsErrorLogsWhere_UserQueryUsesExistsSubquery(t *testing.T) {
	filter := &service.OpsErrorLogFilter{
		UserQuery: "admin@",
	}

	where, args := buildOpsErrorLogsWhere(filter)
	if where == "" {
		t.Fatalf("where should not be empty")
	}
	if len(args) != 1 {
		t.Fatalf("args len = %d, want 1", len(args))
	}
	if !strings.Contains(where, "EXISTS (SELECT 1 FROM users u WHERE u.id = e.user_id AND u.email ILIKE $") {
		t.Fatalf("where should include EXISTS user email condition: %s", where)
	}
}

func TestBuildOpsErrorLogsWhere_DefaultErrorsViewMatchesDashboardScope(t *testing.T) {
	where, _ := buildOpsErrorLogsWhere(&service.OpsErrorLogFilter{})

	for _, want := range []string{
		"COALESCE(e.status_code, 0) >= 400",
		"COALESCE(e.is_count_tokens, false) = false",
		"COALESCE(e.is_business_limited,false) = false",
		"COALESCE(e.rectifier_retry_count, 0) = 0",
		opsErrorEffectiveStatusExpr("e") + " NOT IN (429, 529)",
	} {
		if !strings.Contains(where, want) {
			t.Fatalf("where should contain %q: %s", want, where)
		}
	}
}

func TestBuildOpsErrorLogsWhere_DefaultErrorsViewUsesUpstreamEventStatusFallback(t *testing.T) {
	where, _ := buildOpsErrorLogsWhere(&service.OpsErrorLogFilter{Phase: "upstream"})

	for _, want := range []string{
		"NULLIF(e.upstream_status_code, 0)",
		"jsonb_array_elements",
		"WITH ORDINALITY",
		"ev.item->>'upstream_status_code'",
		"NULLIF(e.status_code, 0)",
		"NOT IN (429, 529)",
	} {
		if !strings.Contains(where, want) {
			t.Fatalf("where should use upstream event status fallback and contain %q: %s", want, where)
		}
	}
}

func TestBuildOpsErrorLogsWhere_ExcludedViewShowsExcludedDashboardRows(t *testing.T) {
	where, _ := buildOpsErrorLogsWhere(&service.OpsErrorLogFilter{View: "excluded"})

	if !strings.Contains(where, "COALESCE(e.is_count_tokens, false) = false") {
		t.Fatalf("where should exclude count token probes: %s", where)
	}
	if !strings.Contains(where, "(COALESCE(e.is_business_limited,false) = true OR COALESCE(e.rectifier_retry_count, 0) > 0 OR "+opsErrorEffectiveStatusExpr("e")+" IN (429, 529))") {
		t.Fatalf("where should include business-limited, rectifier retry, or upstream 429/529 rows: %s", where)
	}
}

func TestBuildOpsErrorLogsWhere_StatusCodesOtherUsesKnownCodeExclusion(t *testing.T) {
	where, args := buildOpsErrorLogsWhere(&service.OpsErrorLogFilter{StatusCodesOther: true})

	if len(args) != 1 {
		t.Fatalf("args len = %d, want 1", len(args))
	}
	if !strings.Contains(where, "NOT ("+opsErrorEffectiveStatusExpr("e")+" = ANY($") {
		t.Fatalf("where should exclude known status codes for other bucket: %s", where)
	}
}
