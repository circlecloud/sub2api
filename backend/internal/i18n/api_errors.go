package i18n

import (
	"fmt"
	"io/fs"
	"net/http"
	"strconv"
	"strings"

	i18nresources "github.com/Wei-Shaw/sub2api/resources/i18n"
	"gopkg.in/yaml.v3"
)

type apiLanguage string

const languageChinese apiLanguage = "zh-CN"
const languageEnglish apiLanguage = "en-US"

type billingMessageCatalog struct {
	insufficientBalance string
	messages            map[string]string
	limitTemplates      map[string]string
}

type billingMessageCatalogFile struct {
	InsufficientBalance string            `yaml:"insufficient_balance"`
	Messages            map[string]string `yaml:"messages"`
	LimitTemplates      map[string]string `yaml:"limit_templates"`
}

var billingMessages = mustLoadBillingMessagesFromResources()

func mustLoadBillingMessagesFromResources() map[apiLanguage]billingMessageCatalog {
	catalogs, err := loadBillingMessagesFromResources()
	if err != nil {
		panic(fmt.Sprintf("load i18n billing messages: %v", err))
	}
	return catalogs
}

func loadBillingMessagesFromResources() (map[apiLanguage]billingMessageCatalog, error) {
	files := map[apiLanguage]string{
		languageChinese: "zh-CN.yaml",
		languageEnglish: "en-US.yaml",
	}
	catalogs := make(map[apiLanguage]billingMessageCatalog, len(files))
	for language, name := range files {
		catalog, err := loadBillingMessageCatalog(i18nresources.FS, name)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", language, err)
		}
		catalogs[language] = catalog
	}
	return catalogs, nil
}

func loadBillingMessageCatalog(fsys fs.FS, name string) (billingMessageCatalog, error) {
	data, err := fs.ReadFile(fsys, name)
	if err != nil {
		return billingMessageCatalog{}, err
	}
	var file billingMessageCatalogFile
	if err := yaml.Unmarshal(data, &file); err != nil {
		return billingMessageCatalog{}, err
	}
	if strings.TrimSpace(file.InsufficientBalance) == "" {
		return billingMessageCatalog{}, fmt.Errorf("missing insufficient_balance")
	}
	if len(file.Messages) == 0 {
		return billingMessageCatalog{}, fmt.Errorf("missing messages")
	}
	if len(file.LimitTemplates) == 0 {
		return billingMessageCatalog{}, fmt.Errorf("missing limit_templates")
	}
	return billingMessageCatalog{
		insufficientBalance: file.InsufficientBalance,
		messages:            file.Messages,
		limitTemplates:      file.LimitTemplates,
	}, nil
}

func LocalizeBillingMessage(req *http.Request, code, reason string, metadata map[string]string, fallback string) string {
	return localizeBillingMessage(req, code, reason, metadata, fallback)
}

func localizeBillingMessage(req *http.Request, code, reason string, metadata map[string]string, fallback string) string {
	catalog := billingMessages[preferredAPILanguage(req)]
	if code == "INSUFFICIENT_BALANCE" || reason == "INSUFFICIENT_BALANCE" {
		if stringMetadata(metadata, "funding_message") != "" {
			message := catalog.messages["INSUFFICIENT_SUBSCRIPTION_FUNDING"]
			if message == "" {
				message = catalog.insufficientBalance
			}
			reasonsKey := "funding_reasons"
			if preferredAPILanguage(req) == languageEnglish {
				reasonsKey = "funding_reasons_en"
			}
			if details := stringMetadata(metadata, reasonsKey); details != "" {
				message += " " + details
			}
			return message
		}
		return catalog.insufficientBalance
	}
	if message := catalog.messages[code]; message != "" {
		return formatBillingMessageTemplate(message, metadata)
	}
	if message := catalog.messages[reason]; message != "" {
		return formatBillingMessageTemplate(message, metadata)
	}

	limitTemplateKey := billingLimitTemplateKey(reason)
	if code != "USAGE_LIMIT_EXCEEDED" && code != "rate_limit_exceeded" && limitTemplateKey == "" {
		return fallback
	}
	if limitTemplateKey == "" {
		limitTemplateKey = "generic"
	}

	if groupName := stringMetadata(metadata, "group_name"); groupName != "" {
		return formatBillingLimitMessage(catalog, limitTemplateKey, groupName, fallback)
	}
	if subscriptionName := stringMetadata(metadata, "subscription_name"); subscriptionName != "" {
		return formatBillingLimitMessage(catalog, limitTemplateKey, subscriptionName, fallback)
	}
	if keyName := stringMetadata(metadata, "api_key_name"); keyName != "" {
		return formatBillingLimitMessage(catalog, limitTemplateKey+"WithKey", keyName, fallback)
	}

	return catalog.limitTemplates[limitTemplateKey+"WithoutName"]
}

func billingLimitTemplateKey(reason string) string {
	switch reason {
	case "DAILY_LIMIT_EXCEEDED":
		return "daily"
	case "WEEKLY_LIMIT_EXCEEDED":
		return "weekly"
	case "MONTHLY_LIMIT_EXCEEDED":
		return "monthly"
	default:
		return ""
	}
}

func stringMetadata(metadata map[string]string, key string) string {
	if metadata == nil {
		return ""
	}
	return strings.TrimSpace(metadata[key])
}

func formatBillingMessageTemplate(message string, metadata map[string]string) string {
	if message == "" || !strings.Contains(message, "{") {
		return message
	}
	replacements := map[string]string{
		"subscription_name": stringMetadata(metadata, "subscription_name"),
		"group_name":        stringMetadata(metadata, "group_name"),
		"expired_at":        stringMetadata(metadata, "expired_at"),
	}
	if replacements["subscription_name"] == "" {
		replacements["subscription_name"] = replacements["group_name"]
	}
	for key, value := range replacements {
		message = strings.ReplaceAll(message, "{"+key+"}", value)
	}
	return message
}

func formatBillingLimitMessage(catalog billingMessageCatalog, key, value, fallback string) string {
	template := catalog.limitTemplates[key]
	if template == "" {
		return fallback
	}
	return strings.Replace(template, "%s", value, 1)
}

func preferredAPILanguage(req *http.Request) apiLanguage {
	if req == nil {
		return languageChinese
	}

	selected := languageChinese
	bestQ := -1.0
	bestIndex := int(^uint(0) >> 1)
	for index, part := range strings.Split(req.Header.Get("Accept-Language"), ",") {
		lang, q, ok := parseAcceptLanguagePart(part)
		if !ok {
			continue
		}

		var candidate apiLanguage
		switch {
		case lang == "en" || strings.HasPrefix(lang, "en-"):
			candidate = languageEnglish
		case lang == "zh" || strings.HasPrefix(lang, "zh-"):
			candidate = languageChinese
		default:
			continue
		}

		if q > bestQ || (q == bestQ && index < bestIndex) {
			selected = candidate
			bestQ = q
			bestIndex = index
		}
	}

	return selected
}

func parseAcceptLanguagePart(part string) (lang string, q float64, ok bool) {
	part = strings.TrimSpace(part)
	if part == "" {
		return "", 0, false
	}

	segments := strings.Split(part, ";")
	lang = strings.ToLower(strings.TrimSpace(segments[0]))
	if lang == "" {
		return "", 0, false
	}

	q = 1.0
	for _, segment := range segments[1:] {
		keyValue := strings.SplitN(strings.TrimSpace(segment), "=", 2)
		if len(keyValue) != 2 || strings.ToLower(strings.TrimSpace(keyValue[0])) != "q" {
			continue
		}
		parsed, err := strconv.ParseFloat(strings.TrimSpace(keyValue[1]), 64)
		if err != nil {
			return "", 0, false
		}
		if parsed < 0 {
			parsed = 0
		} else if parsed > 1 {
			parsed = 1
		}
		q = parsed
	}

	return lang, q, true
}
