package i18n

import (
	"io/fs"
	"net/http"
	"strings"
	"testing"

	i18nresources "github.com/Wei-Shaw/sub2api/resources/i18n"
)

func TestLocalizeBillingMessageSubscriptionFunding(t *testing.T) {
	for _, language := range []string{"zh-CN", "en-US"} {
		t.Run(language, func(t *testing.T) {
			req, _ := http.NewRequest(http.MethodGet, "/v1/test", nil)
			req.Header.Set("Accept-Language", language)
			metadata := map[string]string{"funding_message": "余额不足，请充值或等待订阅额度重置", "funding_reasons": "订阅 A：日额度已达上限; 账户余额不足", "funding_reasons_en": "Subscription A: daily quota reached; Account balance insufficient"}
			got := LocalizeBillingMessage(req, "INSUFFICIENT_BALANCE", "", metadata, "fallback")
			if language == "en-US" {
				if !strings.Contains(got, "wait for subscription quota to reset") || !strings.Contains(got, "Subscription A: daily quota reached") || strings.Contains(got, "余额") {
					t.Fatalf("English funding error = %q", got)
				}
			} else if !strings.Contains(got, "等待订阅额度重置") || !strings.Contains(got, "订阅 A：日额度已达上限") {
				t.Fatalf("Chinese funding error = %q", got)
			}
			without := LocalizeBillingMessage(req, "INSUFFICIENT_BALANCE", "", nil, "fallback")
			if without != billingMessages[preferredAPILanguage(req)].insufficientBalance {
				t.Fatalf("ordinary balance error changed: %q", without)
			}
			delete(metadata, "funding_reasons_en")
			if language == "en-US" && strings.Contains(LocalizeBillingMessage(req, "INSUFFICIENT_BALANCE", "", metadata, "fallback"), "订阅") {
				t.Fatal("missing translated detail must not force Chinese into an English response")
			}
		})
	}
}

func TestLoadBillingMessagesFromResources(t *testing.T) {
	if _, err := fs.Stat(i18nresources.FS, "zh-CN.yaml"); err != nil {
		t.Fatalf("zh-CN.yaml missing: %v", err)
	}
	if _, err := fs.Stat(i18nresources.FS, "en-US.yaml"); err != nil {
		t.Fatalf("en-US.yaml missing: %v", err)
	}
	catalogs, err := loadBillingMessagesFromResources()
	if err != nil {
		t.Fatalf("loadBillingMessagesFromResources() error = %v", err)
	}
	if got := catalogs[languageChinese].limitTemplates["daily"]; got != "分组「%s」今日用量已达上限" {
		t.Fatalf("zh daily template = %q", got)
	}
	if got := catalogs[languageEnglish].limitTemplates["genericWithKey"]; got != "API Key \"%s\" has reached its group usage limit" {
		t.Fatalf("en genericWithKey template = %q", got)
	}
}

func TestBillingMessageResourcesDoNotEmbedObsoleteJSONFiles(t *testing.T) {
	entries, err := fs.ReadDir(i18nresources.FS, ".")
	if err != nil {
		t.Fatalf("read embedded i18n resources: %v", err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".json") {
			t.Fatalf("obsolete JSON i18n resource embedded: %s", entry.Name())
		}
	}
}

func TestLocalizeBillingMessageUsesCatalogForKnownBillingErrors(t *testing.T) {
	req, err := http.NewRequest(http.MethodGet, "/v1/test", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	tests := []struct {
		name     string
		code     string
		reason   string
		metadata map[string]string
		want     string
	}{
		{name: "insufficient balance", code: "INSUFFICIENT_BALANCE"},
		{name: "group limit", code: "USAGE_LIMIT_EXCEEDED", reason: "DAILY_LIMIT_EXCEEDED", metadata: map[string]string{"group_name": "Pro"}, want: "分组「Pro」今日用量已达上限"},
		{name: "api key rate limit", code: "rate_limit_exceeded", reason: "API_KEY_RATE_1D_EXCEEDED"},
		{name: "rpm limit", code: "rate_limit_exceeded", reason: "GROUP_RPM_EXCEEDED"},
		{name: "billing service unavailable", code: "BILLING_SERVICE_ERROR"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := localizeBillingMessage(req, tt.code, tt.reason, tt.metadata, "fallback")
			if tt.want != "" {
				if got != tt.want {
					t.Fatalf("localizeBillingMessage() = %q, want %q", got, tt.want)
				}
				return
			}
			if got == "" || got == "fallback" {
				t.Fatalf("localizeBillingMessage() = %q, want catalog message", got)
			}
		})
	}
}

func TestLocalizeBillingMessageFallsBackForUnknownErrors(t *testing.T) {
	req, err := http.NewRequest(http.MethodGet, "/v1/test", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	if got := localizeBillingMessage(req, "UNKNOWN", "UNKNOWN", nil, "fallback"); got != "fallback" {
		t.Fatalf("localizeBillingMessage() = %q, want fallback", got)
	}
}

func TestPreferredAPILanguage(t *testing.T) {
	tests := []struct {
		name           string
		acceptLanguage string
		want           apiLanguage
	}{
		{
			name: "missing header defaults to Chinese",
			want: languageChinese,
		},
		{
			name:           "explicit English preference returns English",
			acceptLanguage: "en-US,en;q=0.9,zh-CN;q=0.8",
			want:           languageEnglish,
		},
		{
			name:           "English base language prefix returns English",
			acceptLanguage: "en-GB,en;q=0.8",
			want:           languageEnglish,
		},
		{
			name:           "Chinese base language prefix returns Chinese",
			acceptLanguage: "zh-TW,zh;q=0.9",
			want:           languageChinese,
		},
		{
			name:           "higher q value selects Chinese",
			acceptLanguage: "zh-CN;q=0.9,en-US;q=0.1",
			want:           languageChinese,
		},
		{
			name:           "higher q value selects English",
			acceptLanguage: "zh-CN;q=0.1,en-US;q=0.9",
			want:           languageEnglish,
		},
		{
			name:           "unrecognized language falls back to Chinese",
			acceptLanguage: "fr-FR,fr;q=0.9",
			want:           languageChinese,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, "/v1/test", nil)
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			if tt.acceptLanguage != "" {
				req.Header.Set("Accept-Language", tt.acceptLanguage)
			}

			if got := preferredAPILanguage(req); got != tt.want {
				t.Fatalf("preferredAPILanguage() = %q, want %q", got, tt.want)
			}
		})
	}
}
