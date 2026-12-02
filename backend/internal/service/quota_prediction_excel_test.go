package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestQuotaPredictionExcelGlobalAndSparkIsolation(t *testing.T) {
	for _, parentType := range []string{AccountTypeOAuth, AccountTypeWeb} {
		for _, viaQuery := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/query=%t", parentType, viaQuery), func(t *testing.T) {
				ctx := context.Background()
				s, cache, logs, parent, _, _ := predictionFixture()
				parent.Type = parentType
				now := time.Now().UTC().Truncate(time.Second).Add(-time.Second)
				parent.CreatedAt = now.Add(-90 * 24 * time.Hour)
				excel := &Account{ID: 201, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, ParentAccountID: &parent.ID, UpstreamProtocol: UpstreamProtocolExcel, QuotaDimension: QuotaDimensionGlobal}
				spark := &Account{ID: 202, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, ParentAccountID: &parent.ID, QuotaDimension: QuotaDimensionSpark}
				excel.CreatedAt, spark.CreatedAt = parent.CreatedAt, parent.CreatedAt
				repo := &stubQuotaAccountRepo{accounts: map[int64]*Account{parent.ID: parent, excel.ID: excel, spark.ID: spark}}
				query := &OpenAIQuotaService{accountRepo: repo, quotaPredictionService: s}
				reset := now.Add(15 * 24 * time.Hour)
				global := &OpenAIRateLimit{PrimaryWindow: &OpenAIRateLimitWindow{UsedPercent: 25, LimitWindowSeconds: 30 * 24 * 3600, ResetAt: reset.Unix()}}
				special := &OpenAIRateLimit{PrimaryWindow: &OpenAIRateLimitWindow{UsedPercent: 75, LimitWindowSeconds: 30 * 24 * 3600, ResetAt: reset.Unix()}}
				usage := &OpenAIQuotaUsage{RateLimit: global, AdditionalRateLimits: []OpenAIAdditionalRateLimit{{MeteredFeature: "codex_bengalfox", RateLimit: special}}}
				if viaQuery {
					query.observeQuotaPrediction(ctx, excel.ID, usage, now)
				} else {
					s.Observe(ctx, excel, openAIQuotaLongProgress(global, now), now, now, true)
				}
				require.Equal(t, parent.ID, logs.id)
				globalDoc, err := cache.Get(ctx, parent.ID, "codex")
				require.NoError(t, err)
				require.NotNil(t, globalDoc)
				require.Equal(t, 25.0, globalDoc.Current.Latest.Percent)
				require.Equal(t, s.Read(ctx, parent, now, false), s.Read(ctx, excel, now, false))
				for _, scope := range []string{"codex", "codex_bengalfox"} {
					doc, err := cache.Get(ctx, excel.ID, scope)
					require.NoError(t, err)
					require.Nil(t, doc)
				}
				query.observeQuotaPrediction(ctx, spark.ID, usage, now)
				require.Equal(t, spark.ID, logs.id)
				sparkDoc, err := cache.Get(ctx, spark.ID, "codex_bengalfox")
				require.NoError(t, err)
				require.NotNil(t, sparkDoc)
				require.Equal(t, 75.0, sparkDoc.Current.Latest.Percent)
				unchanged, _ := cache.Get(ctx, parent.ID, "codex")
				require.Equal(t, globalDoc, unchanged)
				require.NotNil(t, s.Read(ctx, spark, now, false).Current)
				query.observeQuotaPrediction(ctx, parent.ID, usage, now.Add(time.Second))
				parentDoc, _ := cache.Get(ctx, parent.ID, "codex")
				require.Equal(t, now.Add(time.Second), parentDoc.Current.Latest.Time)
			})
		}
	}
}
