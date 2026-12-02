//go:build integration

package repository

import (
	"context"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/ent/setting"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/suite"
)

type SettingRepoSuite struct {
	suite.Suite
	ctx  context.Context
	repo *settingRepository
}

func (s *SettingRepoSuite) SetupTest() {
	s.ctx = context.Background()
	tx := testEntTx(s.T())
	s.repo = NewSettingRepository(tx.Client()).(*settingRepository)
}

func TestSettingRepoSuite(t *testing.T) {
	suite.Run(t, new(SettingRepoSuite))
}

func (s *SettingRepoSuite) TestGetOrCreateValue_Creates() {
	key := service.SettingKeyOpenAISIWCHostID
	initial := "urn:uuid:" + uuid.NewString()

	got, err := s.repo.GetOrCreateValue(s.ctx, key, initial)
	s.Require().NoError(err)
	s.Require().Equal(initial, got)
	stored, err := s.repo.Get(s.ctx, key)
	s.Require().NoError(err)
	s.Require().Equal(initial, stored.Value)
}

func (s *SettingRepoSuite) TestGetOrCreateValue_Idempotent() {
	for _, existing := range []string{"urn:uuid:" + uuid.NewString(), ""} {
		key := "get_or_create_existing_" + uuid.NewString()
		s.Require().NoError(s.repo.Set(s.ctx, key, existing))
		before, err := s.repo.Get(s.ctx, key)
		s.Require().NoError(err)

		for range 3 {
			got, err := s.repo.GetOrCreateValue(s.ctx, key, "urn:uuid:"+uuid.NewString())
			s.Require().NoError(err, "reuse existing value %q", existing)
			s.Require().Equal(existing, got)
		}

		after, err := s.repo.Get(s.ctx, key)
		s.Require().NoError(err)
		s.Require().Equal(before, after, "initialization must not change the row or its timestamp")
	}
}

func (s *SettingRepoSuite) TestGetOrCreateValue_Concurrent() {
	ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
	defer cancel()
	// Use the harness's connection pool so callers contend across independent transactions.
	t := s.T()
	repo := NewSettingRepository(testEntClient(t)).(*settingRepository)
	key := "get_or_create_concurrent_" + uuid.NewString()
	t.Cleanup(func() {
		if err := repo.Delete(context.Background(), key); err != nil {
			t.Errorf("delete concurrent setting: %v", err)
		}
	})

	const callers = 16
	type result struct {
		value string
		err   error
	}
	initials := make([]string, callers)
	results := make(chan result, callers)
	start := make(chan struct{})
	var workers sync.WaitGroup
	for i := range callers {
		initials[i] = "urn:uuid:" + uuid.NewString()
		workers.Add(1)
		go func(initial string) {
			defer workers.Done()
			<-start
			value, err := repo.GetOrCreateValue(ctx, key, initial)
			results <- result{value: value, err: err}
		}(initials[i])
	}
	close(start)
	workers.Wait()
	close(results)

	stored, err := repo.GetValue(ctx, key)
	s.Require().NoError(err)
	s.Require().Contains(initials, stored)
	for got := range results {
		s.Require().NoError(got.err)
		s.Require().Equal(stored, got.value)
	}
	count, err := repo.client.Setting.Query().Where(setting.KeyEQ(key)).Count(ctx)
	s.Require().NoError(err)
	s.Require().Equal(1, count)

	got, err := repo.GetOrCreateValue(ctx, key, "urn:uuid:"+uuid.NewString())
	s.Require().NoError(err)
	s.Require().Equal(stored, got)
}

func (s *SettingRepoSuite) TestGetOrCreateValue_SIWCGenerateAuthURLReusesHost() {
	host := "urn:uuid:" + uuid.NewString()
	s.Require().NoError(s.repo.Set(s.ctx, service.SettingKeyOpenAISIWCHostID, host))
	account := mustCreateAccount(s.T(), s.repo.client, &service.Account{
		Name:        "siwc-settings-regression",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeOAuth,
		Credentials: map[string]any{"oauth_flow": "siwc"},
	})
	accounts := NewAccountRepository(s.repo.client, integrationDB, nil)
	oauth := service.NewOpenAIOAuthService(nil, nil)
	s.T().Cleanup(oauth.Stop)
	oauth.SetSIWCDependencies(accounts, s.repo, nil, nil)

	var previousSession string
	for range 2 {
		result, err := oauth.GenerateAuthURLForContext(s.ctx, service.OpenAIAuthURLInput{
			OAuthFlow: "siwc", AccountID: account.ID, AdminID: 20,
		})
		s.Require().NoError(err)
		parsed, err := url.Parse(result.AuthURL)
		s.Require().NoError(err)
		s.Require().Equal(host, parsed.Query().Get("ext_agent_host_id"))
		s.Require().NotEmpty(result.SessionID)
		s.Require().NotEqual(previousSession, result.SessionID)
		previousSession = result.SessionID
	}
	stored, err := s.repo.GetValue(s.ctx, service.SettingKeyOpenAISIWCHostID)
	s.Require().NoError(err)
	s.Require().Equal(host, stored)
}

func (s *SettingRepoSuite) TestGetOrCreateValue_ContextCanceled() {
	key := "get_or_create_canceled"
	s.Require().NoError(s.repo.Set(s.ctx, key, "existing"))
	ctx, cancel := context.WithCancel(s.ctx)
	cancel()

	got, err := s.repo.GetOrCreateValue(ctx, key, "replacement")
	s.Require().ErrorIs(err, context.Canceled)
	s.Require().Empty(got)
	stored, err := s.repo.GetValue(s.ctx, key)
	s.Require().NoError(err)
	s.Require().Equal("existing", stored)
}

func (s *SettingRepoSuite) TestGetOrCreateValue_DatabaseError() {
	key := "get_or_create_db_error"
	s.Require().NoError(s.repo.Set(s.ctx, key, "existing"))

	got, err := s.repo.GetOrCreateValue(s.ctx, key, "invalid\x00value")
	var dbErr *pq.Error
	s.Require().ErrorAs(err, &dbErr)
	s.Require().Equal(pq.ErrorCode("22021"), dbErr.Code, "PostgreSQL must reject NUL in a text value")
	s.Require().Empty(got)
}

func (s *SettingRepoSuite) TestSetAndGetValue() {
	s.Require().NoError(s.repo.Set(s.ctx, "k1", "v1"), "Set")
	got, err := s.repo.GetValue(s.ctx, "k1")
	s.Require().NoError(err, "GetValue")
	s.Require().Equal("v1", got, "GetValue mismatch")
}

func (s *SettingRepoSuite) TestSet_Upsert() {
	s.Require().NoError(s.repo.Set(s.ctx, "k1", "v1"), "Set")
	s.Require().NoError(s.repo.Set(s.ctx, "k1", "v2"), "Set upsert")
	got, err := s.repo.GetValue(s.ctx, "k1")
	s.Require().NoError(err, "GetValue after upsert")
	s.Require().Equal("v2", got, "upsert mismatch")
}

func (s *SettingRepoSuite) TestGetValue_Missing() {
	_, err := s.repo.GetValue(s.ctx, "nonexistent")
	s.Require().Error(err, "expected error for missing key")
	s.Require().ErrorIs(err, service.ErrSettingNotFound)
}

func (s *SettingRepoSuite) TestSetMultiple_AndGetMultiple() {
	s.Require().NoError(s.repo.SetMultiple(s.ctx, map[string]string{"k2": "v2", "k3": "v3"}), "SetMultiple")
	m, err := s.repo.GetMultiple(s.ctx, []string{"k2", "k3"})
	s.Require().NoError(err, "GetMultiple")
	s.Require().Equal("v2", m["k2"])
	s.Require().Equal("v3", m["k3"])
}

func (s *SettingRepoSuite) TestGetMultiple_EmptyKeys() {
	m, err := s.repo.GetMultiple(s.ctx, []string{})
	s.Require().NoError(err, "GetMultiple with empty keys")
	s.Require().Empty(m, "expected empty map")
}

func (s *SettingRepoSuite) TestGetMultiple_Subset() {
	s.Require().NoError(s.repo.SetMultiple(s.ctx, map[string]string{"a": "1", "b": "2", "c": "3"}))
	m, err := s.repo.GetMultiple(s.ctx, []string{"a", "c", "nonexistent"})
	s.Require().NoError(err, "GetMultiple subset")
	s.Require().Equal("1", m["a"])
	s.Require().Equal("3", m["c"])
	_, exists := m["nonexistent"]
	s.Require().False(exists, "nonexistent key should not be in map")
}

func (s *SettingRepoSuite) TestGetAll() {
	s.Require().NoError(s.repo.SetMultiple(s.ctx, map[string]string{"x": "1", "y": "2"}))
	all, err := s.repo.GetAll(s.ctx)
	s.Require().NoError(err, "GetAll")
	s.Require().GreaterOrEqual(len(all), 2, "expected at least 2 settings")
	s.Require().Equal("1", all["x"])
	s.Require().Equal("2", all["y"])
}

func (s *SettingRepoSuite) TestDelete() {
	s.Require().NoError(s.repo.Set(s.ctx, "todelete", "val"))
	s.Require().NoError(s.repo.Delete(s.ctx, "todelete"), "Delete")
	_, err := s.repo.GetValue(s.ctx, "todelete")
	s.Require().Error(err, "expected missing key error after Delete")
	s.Require().ErrorIs(err, service.ErrSettingNotFound)
}

func (s *SettingRepoSuite) TestDelete_Idempotent() {
	// Delete a key that doesn't exist should not error
	s.Require().NoError(s.repo.Delete(s.ctx, "nonexistent_delete"), "Delete nonexistent should be idempotent")
}

func (s *SettingRepoSuite) TestSetMultiple_Upsert() {
	s.Require().NoError(s.repo.Set(s.ctx, "upsert_key", "old_value"))
	s.Require().NoError(s.repo.SetMultiple(s.ctx, map[string]string{"upsert_key": "new_value", "new_key": "new_val"}))

	got, err := s.repo.GetValue(s.ctx, "upsert_key")
	s.Require().NoError(err)
	s.Require().Equal("new_value", got, "SetMultiple should upsert existing key")

	got2, err := s.repo.GetValue(s.ctx, "new_key")
	s.Require().NoError(err)
	s.Require().Equal("new_val", got2)
}

// TestSet_EmptyValue 测试保存空字符串值
// 这是一个回归测试，确保可选设置（如站点Logo、API端点地址等）可以保存为空字符串
func (s *SettingRepoSuite) TestSet_EmptyValue() {
	// 测试 Set 方法保存空值
	s.Require().NoError(s.repo.Set(s.ctx, "empty_key", ""), "Set with empty value should succeed")

	got, err := s.repo.GetValue(s.ctx, "empty_key")
	s.Require().NoError(err, "GetValue for empty value")
	s.Require().Equal("", got, "empty value should be preserved")
}

// TestSetMultiple_WithEmptyValues 测试批量保存包含空字符串的设置
// 模拟用户保存站点设置时部分字段为空的场景
func (s *SettingRepoSuite) TestSetMultiple_WithEmptyValues() {
	// 模拟保存站点设置，部分字段有值，部分字段为空
	settings := map[string]string{
		"site_name":     "Sub2api",
		"site_subtitle": "Subscription to API",
		"site_logo":     "", // 用户未上传Logo
		"api_base_url":  "", // 用户未设置API地址
		"contact_info":  "", // 用户未设置联系方式
		"doc_url":       "", // 用户未设置文档链接
	}

	s.Require().NoError(s.repo.SetMultiple(s.ctx, settings), "SetMultiple with empty values should succeed")

	// 验证所有值都正确保存
	result, err := s.repo.GetMultiple(s.ctx, []string{"site_name", "site_subtitle", "site_logo", "api_base_url", "contact_info", "doc_url"})
	s.Require().NoError(err, "GetMultiple after SetMultiple with empty values")

	s.Require().Equal("Sub2api", result["site_name"])
	s.Require().Equal("Subscription to API", result["site_subtitle"])
	s.Require().Equal("", result["site_logo"], "empty site_logo should be preserved")
	s.Require().Equal("", result["api_base_url"], "empty api_base_url should be preserved")
	s.Require().Equal("", result["contact_info"], "empty contact_info should be preserved")
	s.Require().Equal("", result["doc_url"], "empty doc_url should be preserved")
}

// TestSetMultiple_UpdateToEmpty 测试将已有值更新为空字符串
// 确保用户可以清空之前设置的值
func (s *SettingRepoSuite) TestSetMultiple_UpdateToEmpty() {
	// 先设置非空值
	s.Require().NoError(s.repo.Set(s.ctx, "clearable_key", "initial_value"))

	got, err := s.repo.GetValue(s.ctx, "clearable_key")
	s.Require().NoError(err)
	s.Require().Equal("initial_value", got)

	// 更新为空值
	s.Require().NoError(s.repo.SetMultiple(s.ctx, map[string]string{"clearable_key": ""}), "Update to empty should succeed")

	got, err = s.repo.GetValue(s.ctx, "clearable_key")
	s.Require().NoError(err)
	s.Require().Equal("", got, "value should be updated to empty string")
}
