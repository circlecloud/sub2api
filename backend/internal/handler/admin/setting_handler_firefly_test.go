package admin

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

const defaultFireFlySettingsJSON = `{"firefly_base_url":"https://firefly-3p.ff.adobe.io","firefly_ims_token_url":"https://adobeid-na1.services.adobe.com/ims/check/v6/token?jslVersion=v2-v0.54.0-3-g58cfcb7","firefly_generate_path":"https://firefly-3p.ff.adobe.io/v2/3p-images/generate-async","firefly_upload_image_path":"https://firefly-3p.ff.adobe.io/v2/storage/image","firefly_poll_attempts":30,"firefly_poll_interval_seconds":4,"firefly_device_ttl_seconds":45,"firefly_default_model_id":"gpt-image-2","firefly_session_pool_mode":"account","firefly_session_warm_pool_enabled":false,"firefly_session_warm_pool_target_ready":0,"firefly_session_warm_pool_low_watermark":0,"firefly_session_warm_pool_per_proxy_target":1,"firefly_session_warm_pool_refill_batch_size":1,"firefly_session_warm_pool_refill_interval_seconds":30,"firefly_session_warm_pool_proxy_cooldown_seconds":60,"firefly_429_session_switches":0,"firefly_reference_download_retries":5,"firefly_result_download_retries":5,"firefly_model_mappings":[{"model_id":"gpt-image-2","upstream_model_id":"gpt-image","upstream_model_version":"2"},{"model_id":"gpt-image-1.5","upstream_model_id":"gpt-image","upstream_model_version":"1.5"},{"model_id":"gpt-image-1","upstream_model_id":"gpt-image","upstream_model_version":"1"},{"model_id":"imagen-4","upstream_model_id":"imagen","upstream_model_version":"4.0-generate-preview"},{"model_id":"imagen-3","upstream_model_id":"imagen","upstream_model_version":"3.0-generate-002"},{"model_id":"gemini-flash-3","upstream_model_id":"gemini-flash","upstream_model_version":"nano-banana-3"},{"model_id":"gemini-flash-1","upstream_model_id":"gemini-flash","upstream_model_version":"nano-banana"},{"model_id":"flux-pro","upstream_model_id":"fluxPro","upstream_model_version":"1.1"},{"model_id":"flux-ultra","upstream_model_id":"fluxUltra","upstream_model_version":"1.1"},{"model_id":"flux-pro-2","upstream_model_id":"flux","upstream_model_version":"fluxPro-2"},{"model_id":"flux-kontext-pro","upstream_model_id":"flux","upstream_model_version":"fluxKontextPro"},{"model_id":"flux-kontext-max","upstream_model_id":"flux","upstream_model_version":"fluxKontextMax"},{"model_id":"runway","upstream_model_id":"runway-gen4-image","upstream_model_version":""}],"firefly_client_id":"clio-playground-web","firefly_origin":"https://firefly.adobe.com","firefly_referer":"https://firefly.adobe.com/","firefly_user_agent":"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/151.0.0.0 Safari/537.36","firefly_token_scope":"AdobeID,firefly_api,openid,pps.read,pps.write,additional_info.projectedProductContext,additional_info.ownerOrg,uds_read,uds_write,ab.manage,read_organizations,additional_info.roles,account_cluster.read,creative_production,tk_platform,tk_platform_sync,profile","firefly_feature_auth_profile_url":"https://bks.adobe.io/v1/feature-auth-profile?include-feature-cost=true&include-effective-quota-balance=true","firefly_ims_validate_token_url":"https://ims-na1.adobelogin.com/ims/validate_token/v1?jslVersion=v2-v0.54.0-3-g58cfcb7"}`

func TestSettingHandlerFireFlySettings_GetAndUpdate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newKiroHandlerSettingRepo()
	svc := service.NewSettingService(repo, nil)
	h := &SettingHandler{settingService: svc}
	r := gin.New()
	r.GET("/firefly", h.GetFireFlySettings)
	r.PUT("/firefly", h.UpdateFireFlySettings)

	getDefault := httptest.NewRecorder()
	r.ServeHTTP(getDefault, httptest.NewRequest(http.MethodGet, "/firefly", nil))
	require.Equal(t, http.StatusOK, getDefault.Code)
	require.JSONEq(t, `{"code":0,"message":"success","data":`+defaultFireFlySettingsJSON+`}`, getDefault.Body.String())
	require.NotContains(t, getDefault.Body.String(), "firefly_model_ids")
	require.NotContains(t, getDefault.Body.String(), "firefly_default_model_version")

	put := httptest.NewRequest(http.MethodPut, "/firefly", bytes.NewBufferString(`{"firefly_base_url":" http://firefly.local ","firefly_ims_token_url":" https://ims.local/token ","firefly_generate_path":" /v2/custom/generate ","firefly_upload_image_path":"https://upload.local/v2/custom/upload?mode=image","firefly_poll_attempts":12,"firefly_poll_interval_seconds":5,"firefly_device_ttl_seconds":60,"firefly_default_model_id":" custom-down ","firefly_default_model_version":" 3 ","firefly_session_pool_mode":" GLOBAL_PROXY ","firefly_session_warm_pool_enabled":true,"firefly_session_warm_pool_target_ready":20,"firefly_session_warm_pool_low_watermark":8,"firefly_session_warm_pool_per_proxy_target":3,"firefly_session_warm_pool_refill_batch_size":5,"firefly_session_warm_pool_refill_interval_seconds":12,"firefly_session_warm_pool_proxy_cooldown_seconds":90,"firefly_429_session_switches":4,"firefly_reference_download_retries":3,"firefly_result_download_retries":7,"firefly_model_mappings":[{"model_id":" custom-down ","upstream_model_id":" upstream-x ","upstream_model_version":" v1 "},{"model_id":"gpt-image-2","upstream_model_id":"gpt-image","upstream_model_version":"2"}],"firefly_client_id":"custom-client","firefly_origin":"https://origin.local","firefly_referer":"https://referer.local/app/","firefly_user_agent":"custom-agent","firefly_token_scope":"scope-a,scope-b","firefly_feature_auth_profile_url":"https://bks.local/profile?quota=1","firefly_ims_validate_token_url":"https://ims.local/validate?version=1"}`))
	put.Header.Set("Content-Type", "application/json")
	putRec := httptest.NewRecorder()
	r.ServeHTTP(putRec, put)
	require.Equal(t, http.StatusOK, putRec.Code)
	require.JSONEq(t, `{"code":0,"message":"success","data":{"firefly_base_url":"http://firefly.local","firefly_ims_token_url":"https://ims.local/token","firefly_generate_path":"http://firefly.local/v2/custom/generate","firefly_upload_image_path":"https://upload.local/v2/custom/upload?mode=image","firefly_poll_attempts":12,"firefly_poll_interval_seconds":5,"firefly_device_ttl_seconds":60,"firefly_default_model_id":"custom-down","firefly_default_model_version":"3","firefly_session_pool_mode":"global_proxy","firefly_session_warm_pool_enabled":true,"firefly_session_warm_pool_target_ready":20,"firefly_session_warm_pool_low_watermark":8,"firefly_session_warm_pool_per_proxy_target":3,"firefly_session_warm_pool_refill_batch_size":5,"firefly_session_warm_pool_refill_interval_seconds":12,"firefly_session_warm_pool_proxy_cooldown_seconds":90,"firefly_429_session_switches":4,"firefly_reference_download_retries":3,"firefly_result_download_retries":7,"firefly_model_mappings":[{"model_id":"custom-down","upstream_model_id":"upstream-x","upstream_model_version":"v1"},{"model_id":"gpt-image-2","upstream_model_id":"gpt-image","upstream_model_version":"2"}],"firefly_client_id":"custom-client","firefly_origin":"https://origin.local","firefly_referer":"https://referer.local/app/","firefly_user_agent":"custom-agent","firefly_token_scope":"scope-a,scope-b","firefly_feature_auth_profile_url":"https://bks.local/profile?quota=1","firefly_ims_validate_token_url":"https://ims.local/validate?version=1"}}`, putRec.Body.String())
	require.NotContains(t, putRec.Body.String(), "firefly_model_ids")
	require.Equal(t, "custom-client", repo.values[service.SettingKeyFireFlyClientID])
	require.Equal(t, "https://origin.local", repo.values[service.SettingKeyFireFlyOrigin])
	require.Equal(t, "https://referer.local/app/", repo.values[service.SettingKeyFireFlyReferer])
	require.Equal(t, "custom-agent", repo.values[service.SettingKeyFireFlyUserAgent])
	require.Equal(t, "scope-a,scope-b", repo.values[service.SettingKeyFireFlyTokenScope])
	require.Equal(t, "https://bks.local/profile?quota=1", repo.values[service.SettingKeyFireFlyFeatureAuthProfileURL])
	require.Equal(t, "https://ims.local/validate?version=1", repo.values[service.SettingKeyFireFlyIMSValidateTokenURL])
	require.Equal(t, "/v2/custom/generate", repo.values[service.SettingKeyFireFlyGeneratePath])
	require.Equal(t, "https://upload.local/v2/custom/upload?mode=image", repo.values[service.SettingKeyFireFlyUploadImagePath])
	require.Equal(t, "4", repo.values[service.SettingKeyFireFly429SessionSwitches])
	require.Equal(t, "3", repo.values[service.SettingKeyFireFlyReferenceDownloadRetries])
	require.Equal(t, "7", repo.values[service.SettingKeyFireFlyResultDownloadRetries])

	patch := httptest.NewRequest(http.MethodPut, "/firefly", bytes.NewBufferString(`{"firefly_poll_attempts":20}`))
	patch.Header.Set("Content-Type", "application/json")
	patchRec := httptest.NewRecorder()
	r.ServeHTTP(patchRec, patch)
	require.Equal(t, http.StatusOK, patchRec.Code)
	require.JSONEq(t, `{"code":0,"message":"success","data":{"firefly_base_url":"http://firefly.local","firefly_ims_token_url":"https://ims.local/token","firefly_generate_path":"http://firefly.local/v2/custom/generate","firefly_upload_image_path":"https://upload.local/v2/custom/upload?mode=image","firefly_poll_attempts":20,"firefly_poll_interval_seconds":5,"firefly_device_ttl_seconds":60,"firefly_default_model_id":"custom-down","firefly_default_model_version":"3","firefly_session_pool_mode":"global_proxy","firefly_session_warm_pool_enabled":true,"firefly_session_warm_pool_target_ready":20,"firefly_session_warm_pool_low_watermark":8,"firefly_session_warm_pool_per_proxy_target":3,"firefly_session_warm_pool_refill_batch_size":5,"firefly_session_warm_pool_refill_interval_seconds":12,"firefly_session_warm_pool_proxy_cooldown_seconds":90,"firefly_429_session_switches":4,"firefly_reference_download_retries":3,"firefly_result_download_retries":7,"firefly_model_mappings":[{"model_id":"custom-down","upstream_model_id":"upstream-x","upstream_model_version":"v1"},{"model_id":"gpt-image-2","upstream_model_id":"gpt-image","upstream_model_version":"2"}],"firefly_client_id":"custom-client","firefly_origin":"https://origin.local","firefly_referer":"https://referer.local/app/","firefly_user_agent":"custom-agent","firefly_token_scope":"scope-a,scope-b","firefly_feature_auth_profile_url":"https://bks.local/profile?quota=1","firefly_ims_validate_token_url":"https://ims.local/validate?version=1"}}`, patchRec.Body.String())
}

func TestSettingHandlerFireFlySettings_PartialUpdateWritesOnlyProvidedKeys(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newKiroHandlerSettingRepo()
	svc := service.NewSettingService(repo, nil)
	h := &SettingHandler{settingService: svc}
	r := gin.New()
	r.PUT("/firefly", h.UpdateFireFlySettings)

	req := httptest.NewRequest(http.MethodPut, "/firefly", bytes.NewBufferString(`{"firefly_poll_attempts":20}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.JSONEq(t, `{"code":0,"message":"success","data":`+defaultFireFlySettingsJSON[:len(defaultFireFlySettingsJSON)-1]+`,"firefly_poll_attempts":20}}`, rec.Body.String())
	require.NotContains(t, rec.Body.String(), "firefly_model_ids")
	require.NotContains(t, rec.Body.String(), "firefly_default_model_version")
	require.Equal(t, map[string]string{service.SettingKeyFireFlyPollAttempts: "20"}, repo.values)
}

func TestSettingHandlerFireFlySettings_PartialIdentityUpdateWritesOnlyProvidedKeys(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newKiroHandlerSettingRepo()
	svc := service.NewSettingService(repo, nil)
	h := &SettingHandler{settingService: svc}
	r := gin.New()
	r.PUT("/firefly", h.UpdateFireFlySettings)

	req := httptest.NewRequest(http.MethodPut, "/firefly", bytes.NewBufferString(`{"firefly_client_id":" custom-client ","firefly_generate_path":" /v2/custom/generate?mode=async "}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"firefly_client_id":"custom-client"`)
	require.Contains(t, rec.Body.String(), `"firefly_generate_path":"https://firefly-3p.ff.adobe.io/v2/custom/generate?mode=async"`)
	require.Equal(t, map[string]string{
		service.SettingKeyFireFlyClientID:     "custom-client",
		service.SettingKeyFireFlyGeneratePath: "/v2/custom/generate?mode=async",
	}, repo.lastSetMultiple)
}

func TestSettingHandlerFireFlySettings_InvalidUpdateReturnsBadRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name string
		body string
		want string
	}{
		{"invalid_url", `{"firefly_base_url":"ftp://firefly.local"}`, "firefly_base_url"},
		{"empty_client_id", `{"firefly_client_id":" "}`, "firefly_client_id"},
		{"invalid_origin", `{"firefly_origin":"ftp://origin.local"}`, "firefly_origin"},
		{"origin_with_userinfo", `{"firefly_origin":"https://user:pass@origin.local"}`, "firefly_origin"},
		{"origin_with_path", `{"firefly_origin":"https://origin.local/app"}`, "firefly_origin"},
		{"origin_with_query", `{"firefly_origin":"https://origin.local?source=firefly"}`, "firefly_origin"},
		{"origin_with_fragment", `{"firefly_origin":"https://origin.local#editor"}`, "firefly_origin"},
		{"invalid_referer", `{"firefly_referer":"mailto:test@example.com"}`, "firefly_referer"},
		{"empty_user_agent", `{"firefly_user_agent":" "}`, "firefly_user_agent"},
		{"empty_token_scope", `{"firefly_token_scope":" "}`, "firefly_token_scope"},
		{"invalid_feature_auth_url", `{"firefly_feature_auth_profile_url":"ftp://bks.local/profile"}`, "firefly_feature_auth_profile_url"},
		{"invalid_ims_validate_url", `{"firefly_ims_validate_token_url":"ftp://ims.local/validate"}`, "firefly_ims_validate_token_url"},
		{"invalid_path", `{"firefly_generate_path":"v2/generate"}`, "firefly_generate_path"},
		{"invalid_absolute_endpoint", `{"firefly_upload_image_path":"ftp://upload.local/image"}`, "firefly_upload_image_path"},
		{"invalid_attempts", `{"firefly_poll_attempts":121}`, "firefly_poll_attempts"},
		{"invalid_session_pool_mode", `{"firefly_session_pool_mode":"proxy"}`, "firefly_session_pool_mode"},
		{"invalid_warm_pool_target_ready", `{"firefly_session_warm_pool_target_ready":1001}`, "firefly_session_warm_pool_target_ready"},
		{"invalid_warm_pool_low_watermark", `{"firefly_session_warm_pool_target_ready":5,"firefly_session_warm_pool_low_watermark":6}`, "firefly_session_warm_pool_low_watermark"},
		{"invalid_warm_pool_per_proxy_target", `{"firefly_session_warm_pool_per_proxy_target":0}`, "firefly_session_warm_pool_per_proxy_target"},
		{"invalid_warm_pool_refill_batch_size", `{"firefly_session_warm_pool_refill_batch_size":65}`, "firefly_session_warm_pool_refill_batch_size"},
		{"invalid_warm_pool_refill_interval", `{"firefly_session_warm_pool_refill_interval_seconds":61}`, "firefly_session_warm_pool_refill_interval_seconds"},
		{"invalid_warm_pool_proxy_cooldown", `{"firefly_session_warm_pool_proxy_cooldown_seconds":601}`, "firefly_session_warm_pool_proxy_cooldown_seconds"},
		{"invalid_session_429_switches_low", `{"firefly_429_session_switches":-1}`, "firefly_429_session_switches"},
		{"invalid_session_429_switches_high", `{"firefly_429_session_switches":11}`, "firefly_429_session_switches"},
		{"invalid_reference_download_retries_low", `{"firefly_reference_download_retries":0}`, "firefly_reference_download_retries"},
		{"invalid_reference_download_retries_high", `{"firefly_reference_download_retries":11}`, "firefly_reference_download_retries"},
		{"invalid_result_download_retries_low", `{"firefly_result_download_retries":0}`, "firefly_result_download_retries"},
		{"invalid_result_download_retries_high", `{"firefly_result_download_retries":11}`, "firefly_result_download_retries"},
		{"empty_model", `{"firefly_default_model_id":" "}`, "firefly_default_model_id"},
		{"empty_mappings", `{"firefly_model_mappings":[]}`, "firefly_model_mappings"},
		{"empty_mapping_model_id", `{"firefly_model_mappings":[{"model_id":" ","upstream_model_id":"gpt-image","upstream_model_version":"2"}]}`, "firefly_model_mappings"},
		{"empty_mapping_upstream_model_id", `{"firefly_model_mappings":[{"model_id":"gpt-image-2","upstream_model_id":" ","upstream_model_version":"2"}]}`, "firefly_model_mappings"},
		{"default_model_not_in_mappings", `{"firefly_default_model_id":"missing","firefly_model_mappings":[{"model_id":"gpt-image-2","upstream_model_id":"gpt-image","upstream_model_version":"2"}]}`, "firefly_default_model_id"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newKiroHandlerSettingRepo()
			svc := service.NewSettingService(repo, nil)
			h := &SettingHandler{settingService: svc}
			r := gin.New()
			r.PUT("/firefly", h.UpdateFireFlySettings)

			req := httptest.NewRequest(http.MethodPut, "/firefly", bytes.NewBufferString(tt.body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			require.Equal(t, http.StatusBadRequest, rec.Code)
			require.Contains(t, rec.Body.String(), tt.want)
		})
	}
}

func TestSettingHandlerFireFlySettings_PartialWarmPoolUpdateWritesOnlyProvidedKeys(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newKiroHandlerSettingRepo()
	svc := service.NewSettingService(repo, nil)
	h := &SettingHandler{settingService: svc}
	r := gin.New()
	r.PUT("/firefly", h.UpdateFireFlySettings)

	req := httptest.NewRequest(http.MethodPut, "/firefly", bytes.NewBufferString(`{"firefly_session_warm_pool_enabled":true,"firefly_session_warm_pool_target_ready":15}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"firefly_session_pool_mode":"account"`)
	require.Contains(t, rec.Body.String(), `"firefly_session_warm_pool_enabled":true`)
	require.Contains(t, rec.Body.String(), `"firefly_session_warm_pool_target_ready":15`)
	require.Equal(t, map[string]string{
		service.SettingKeyFireFlySessionWarmPoolEnabled:     "true",
		service.SettingKeyFireFlySessionWarmPoolTargetReady: "15",
	}, repo.lastSetMultiple)
}

func TestSettingHandlerFireFlySettings_PartialRetryUpdateWritesOnlyProvidedKeys(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newKiroHandlerSettingRepo()
	svc := service.NewSettingService(repo, nil)
	h := &SettingHandler{settingService: svc}
	r := gin.New()
	r.PUT("/firefly", h.UpdateFireFlySettings)

	req := httptest.NewRequest(http.MethodPut, "/firefly", bytes.NewBufferString(`{"firefly_429_session_switches":10,"firefly_reference_download_retries":1,"firefly_result_download_retries":10}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"firefly_429_session_switches":10`)
	require.Contains(t, rec.Body.String(), `"firefly_reference_download_retries":1`)
	require.Contains(t, rec.Body.String(), `"firefly_result_download_retries":10`)
	require.Equal(t, map[string]string{
		service.SettingKeyFireFly429SessionSwitches:       "10",
		service.SettingKeyFireFlyReferenceDownloadRetries: "1",
		service.SettingKeyFireFlyResultDownloadRetries:    "10",
	}, repo.lastSetMultiple)
}

func TestSettingHandlerFireFlySettings_LegacyModelIDsRequestReturnsMappings(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newKiroHandlerSettingRepo()
	svc := service.NewSettingService(repo, nil)
	h := &SettingHandler{settingService: svc}
	r := gin.New()
	r.PUT("/firefly", h.UpdateFireFlySettings)

	req := httptest.NewRequest(http.MethodPut, "/firefly", bytes.NewBufferString(`{"firefly_default_model_id":"custom-x","firefly_model_ids":[" gpt-image-2 ","custom-x","gpt-image-2"]}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.JSONEq(t, `{"code":0,"message":"success","data":{"firefly_base_url":"https://firefly-3p.ff.adobe.io","firefly_ims_token_url":"https://adobeid-na1.services.adobe.com/ims/check/v6/token?jslVersion=v2-v0.54.0-3-g58cfcb7","firefly_generate_path":"https://firefly-3p.ff.adobe.io/v2/3p-images/generate-async","firefly_upload_image_path":"https://firefly-3p.ff.adobe.io/v2/storage/image","firefly_poll_attempts":30,"firefly_poll_interval_seconds":4,"firefly_device_ttl_seconds":45,"firefly_default_model_id":"custom-x","firefly_session_pool_mode":"account","firefly_session_warm_pool_enabled":false,"firefly_session_warm_pool_target_ready":0,"firefly_session_warm_pool_low_watermark":0,"firefly_session_warm_pool_per_proxy_target":1,"firefly_session_warm_pool_refill_batch_size":1,"firefly_session_warm_pool_refill_interval_seconds":30,"firefly_session_warm_pool_proxy_cooldown_seconds":60,"firefly_429_session_switches":0,"firefly_reference_download_retries":5,"firefly_result_download_retries":5,"firefly_model_mappings":[{"model_id":"gpt-image-2","upstream_model_id":"gpt-image","upstream_model_version":"2"},{"model_id":"custom-x","upstream_model_id":"custom-x","upstream_model_version":""}],"firefly_client_id":"clio-playground-web","firefly_origin":"https://firefly.adobe.com","firefly_referer":"https://firefly.adobe.com/","firefly_user_agent":"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/151.0.0.0 Safari/537.36","firefly_token_scope":"AdobeID,firefly_api,openid,pps.read,pps.write,additional_info.projectedProductContext,additional_info.ownerOrg,uds_read,uds_write,ab.manage,read_organizations,additional_info.roles,account_cluster.read,creative_production,tk_platform,tk_platform_sync,profile","firefly_feature_auth_profile_url":"https://bks.adobe.io/v1/feature-auth-profile?include-feature-cost=true&include-effective-quota-balance=true","firefly_ims_validate_token_url":"https://ims-na1.adobelogin.com/ims/validate_token/v1?jslVersion=v2-v0.54.0-3-g58cfcb7"}}`, rec.Body.String())
	require.NotContains(t, rec.Body.String(), "firefly_model_ids")
	require.NotContains(t, rec.Body.String(), "firefly_default_model_version")
	require.Contains(t, repo.lastSetMultiple, service.SettingKeyFireFlyModelMappings)
	require.NotContains(t, repo.lastSetMultiple, service.SettingKeyFireFlyModelIDs)

	keys := fireFlySettingsRequestKeys(&UpdateFireFlySettingsRequest{ModelIDs: []string{"custom-x"}})
	require.Contains(t, keys, service.SettingKeyFireFlyModelMappings)
	require.NotContains(t, keys, service.SettingKeyFireFlyModelIDs)
}
