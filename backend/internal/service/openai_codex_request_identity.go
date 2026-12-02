package service

import (
	"net/http"
	"strings"
)

// codexQuotaAccountForRequest binds evidence to the credentials actually sent,
// which can differ from the selected scheduler snapshot after token refresh.
func codexQuotaAccountForRequest(account *Account, headers http.Header) *Account {
	if account == nil {
		return account
	}
	observed := *account
	observed.Credentials = make(map[string]any, len(account.Credentials)+2)
	for key, value := range account.Credentials {
		observed.Credentials[key] = value
	}
	token := ""
	if fields := strings.Fields(headers.Get("Authorization")); len(fields) == 2 && strings.EqualFold(fields[0], "Bearer") {
		token = fields[1]
	}
	observed.Credentials["access_token"] = token
	observed.Credentials["chatgpt_account_id"] = strings.TrimSpace(headers.Get("ChatGPT-Account-ID"))
	return &observed
}

func codexQuotaAccountForResponse(account *Account, response *http.Response) *Account {
	if response == nil || response.Request == nil {
		return account
	}
	return codexQuotaAccountForRequest(account, response.Request.Header)
}
