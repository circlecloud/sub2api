package service

import (
	"fmt"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// BulkAccountTargetCapabilities describes the intersection for all preview targets.
// It contains identity only; no credentials or parent login details are exposed.
type BulkAccountTargetCapabilities struct {
	IdentityComplete         bool `json:"identity_complete"`
	AllExcel                 bool `json:"all_excel"`
	HasExcel                 bool `json:"has_excel"`
	HasOtherShadow           bool `json:"has_other_shadow"`
	CanEditProxy             bool `json:"can_edit_proxy"`
	CanEditExcelFastBilling  bool `json:"can_edit_excel_fast_billing"`
	CanEditTempUnschedulable bool `json:"can_edit_temp_unschedulable"`
	CanEditCompact           bool `json:"can_edit_compact"`
	CanEditLongContext       bool `json:"can_edit_long_context"`
	MinConcurrency           int  `json:"min_concurrency"`
}

// SummarizeBulkAccountCapabilities requires the full identity of every target.
// Missing identity fails closed; ordinary accounts may omit ParentAccountID.
func SummarizeBulkAccountCapabilities(accounts []*Account) *BulkAccountTargetCapabilities {
	c := &BulkAccountTargetCapabilities{IdentityComplete: true, MinConcurrency: 1}
	if len(accounts) == 0 {
		return c
	}
	c.AllExcel, c.CanEditProxy, c.CanEditTempUnschedulable = true, true, true
	c.CanEditCompact, c.CanEditLongContext = true, true
	hasPrimary := false
	for _, account := range accounts {
		excel := isExcelProxyEditable(account)
		otherShadow := account.IsShadow() && !excel
		siwc := account.UpstreamProtocolOrDefault() == UpstreamProtocolSIWC && bulkAccountIdentityComplete(account)
		c.HasExcel = c.HasExcel || excel
		c.HasOtherShadow = c.HasOtherShadow || otherShadow
		if !bulkAccountIdentityComplete(account) {
			c.IdentityComplete = false
			c.AllExcel = false
			continue
		}
		c.AllExcel = c.AllExcel && excel
		c.CanEditProxy = c.CanEditProxy && (!otherShadow || siwc)
		c.CanEditTempUnschedulable = c.CanEditTempUnschedulable && !otherShadow
		c.CanEditCompact = c.CanEditCompact && !excel && !siwc && account.Platform == PlatformOpenAI && supportsOpenAILongContextBilling(account.Type)
		hasPrimary = hasPrimary || !account.IsShadow()
		// Ordinary accounts own this setting; default-protocol OAuth shadows
		// participate through the existing inherited_count contract.
		longContextTarget := !account.IsShadow() || (account.Type == AccountTypeOAuth && account.UpstreamProtocolOrDefault() == UpstreamProtocolDefault)
		c.CanEditLongContext = c.CanEditLongContext && longContextTarget && account.Platform == PlatformOpenAI && supportsOpenAILongContextBilling(account.Type)
	}
	c.CanEditLongContext = c.CanEditLongContext && hasPrimary
	if !c.IdentityComplete {
		c.CanEditProxy, c.CanEditTempUnschedulable, c.CanEditCompact, c.CanEditLongContext = false, false, false, false
	}
	c.CanEditExcelFastBilling = c.IdentityComplete && c.AllExcel
	if c.CanEditExcelFastBilling {
		c.MinConcurrency = 0
	}
	return c
}

func bulkAccountIdentityComplete(account *Account) bool {
	if account == nil || account.ID <= 0 || account.Platform == "" || account.Type == "" {
		return false
	}
	protocol, quota := account.UpstreamProtocolOrDefault(), account.QuotaDimensionOrDefault()
	if protocol == UpstreamProtocolSIWC {
		return account.Platform == PlatformOpenAI && account.Type == AccountTypeOAuth &&
			account.ParentAccountID != nil && *account.ParentAccountID > 0 && *account.ParentAccountID != account.ID && quota == QuotaDimensionGlobal
	}
	if account.ParentAccountID == nil {
		return protocol != UpstreamProtocolExcel && quota != QuotaDimensionSpark
	}
	return *account.ParentAccountID > 0 &&
		(protocol == UpstreamProtocolDefault || protocol == UpstreamProtocolExcel) &&
		(quota == QuotaDimensionGlobal || quota == QuotaDimensionSpark)
}

// Validate sensitive patches against freshly loaded targets before any write.
func validateBulkAccountCapabilities(input *BulkUpdateAccountsInput, targets map[int64]*Account) error {
	_, fast := input.Credentials[excelFastBillingCredentialKey]
	_, compact := input.Credentials["compact_model_mapping"]
	_, rules := input.Credentials["temp_unschedulable_rules"]
	_, enabled := input.Credentials["temp_unschedulable_enabled"]
	for _, id := range input.AccountIDs {
		account := targets[id]
		if account == nil {
			return ErrAccountNotFound
		}
		excel := isExcelProxyEditable(account)
		message := ""
		switch {
		case fast && !excel:
			message = "Excel Fast billing requires all targets to be valid Excel accounts"
		case compact && (account.IsBasispointsExcelShadow() || account.UpstreamProtocolOrDefault() == UpstreamProtocolSIWC):
			message = "Compact mapping is not editable for Excel or SIWC accounts"
		case (rules || enabled) && account.IsShadow() && !excel:
			message = "temporary rules require ordinary or valid Excel accounts"
		case input.Concurrency != nil && (*input.Concurrency < 0 || (*input.Concurrency == 0 && !excel)):
			message = "zero concurrency requires all targets to be valid Excel accounts"
		}
		if message != "" {
			return infraerrors.BadRequest("ACCOUNT_BULK_CAPABILITY_MISMATCH", fmt.Sprintf("account %d: %s; refresh target capabilities", id, message))
		}
	}
	if fast {
		if _, err := parseExcelFastBillingConfig(input.Credentials[excelFastBillingCredentialKey]); err != nil {
			return infraerrors.BadRequest("ACCOUNT_BULK_CAPABILITY_MISMATCH", err.Error())
		}
	}
	return nil
}
