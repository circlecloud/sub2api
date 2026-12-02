//go:build slow

package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image/color"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestSlowExcelImageIngressPreservesTextLimits(t *testing.T) {
	runExcelImageIngressTextParts(t, openAIImageMaxTextPartSize+1)
}

func TestSlowExcelImageMultipartReferenceImagePolicy(t *testing.T) {
	runExcelImageMultipartReferenceImagePolicy(t, 21*1024*1024)
}

func TestSlowExcelImageReferenceBytesIgnoreLocalImageBudget(t *testing.T) {
	runExcelImageReferenceBytesIgnoreLocalImageBudget(t, 33*1024*1024)
}

func TestSlowExcelImageLargeReferenceIngressSchedulingAndForward(t *testing.T) {
	upload := excelCollageTestUpload(t, 1, 1, color.Black)
	upload.Data = append(upload.Data, make([]byte, openAIImageMaxUploadPartSize+1-len(upload.Data))...)
	dataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(upload.Data)
	for _, kind := range []string{"multipart_image", "multipart_file", "json", "responses_image", "responses_file"} {
		t.Run(kind, func(t *testing.T) {
			transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				require.Equal(t, excelImagesEndpointPrefix+"edits", req.URL.Path)
				_, params, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
				require.NoError(t, err)
				reader := multipart.NewReader(req.Body, params["boundary"])
				found := false
				for {
					part, err := reader.NextPart()
					if err == io.EOF {
						break
					}
					require.NoError(t, err)
					if part.FormName() == "image" {
						data, err := io.ReadAll(part)
						require.NoError(t, err)
						require.Equal(t, "image/webp", http.DetectContentType(data))
						require.Equal(t, "image/webp", part.Header.Get("Content-Type"))
						require.True(t, strings.HasSuffix(part.FileName(), ".webp"))
						require.LessOrEqual(t, int64(len(data)), excelUploadMaxBytes)
						found = true
					}
				}
				require.True(t, found)
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(excelImageResponseFixture(`{"input_tokens":1,"output_tokens":1}`)))}, nil
			}}
			svc := excelImageServiceFixture(transport)
			c, _ := excelTestContext("")
			c.Request.URL.Path = openAIImagesEditsEndpoint
			var body []byte
			var task *OpenAIImageTask
			var err error
			if strings.HasPrefix(kind, "responses_") {
				item := fmt.Sprintf(`{"type":"input_image","image_url":%q}`, dataURL)
				if kind == "responses_file" {
					item = fmt.Sprintf(`{"type":"input_file","filename":"large.png","file_data":%q}`, dataURL)
				}
				body = []byte(fmt.Sprintf(`{"model":"gpt-image-2","input":[{"role":"user","content":[{"type":"input_text","text":"draw"},%s]}]}`, item))
				task, err = ParseOpenAIResponsesImageTask(body)
			} else {
				if strings.HasPrefix(kind, "multipart_") {
					var incoming bytes.Buffer
					writer := multipart.NewWriter(&incoming)
					require.NoError(t, writer.WriteField("model", "gpt-image-2"))
					require.NoError(t, writer.WriteField("prompt", "draw"))
					part, err := writer.CreateFormFile(strings.TrimPrefix(kind, "multipart_"), "large.png")
					require.NoError(t, err)
					_, err = part.Write(upload.Data)
					require.NoError(t, err)
					require.NoError(t, writer.Close())
					body = incoming.Bytes()
					c.Request.Header.Set("Content-Type", writer.FormDataContentType())
				} else {
					body = []byte(fmt.Sprintf(`{"model":"gpt-image-2","prompt":"draw","image":%q}`, dataURL))
					c.Request.Header.Set("Content-Type", "application/json")
				}
				model, modelErr := ExtractOpenAIImagesRequestModel(c.GetHeader("Content-Type"), body)
				require.NoError(t, modelErr)
				require.Equal(t, "gpt-image-2", model)
				parsed, parseErr := svc.ParseOpenAIImagesRequest(c, body)
				require.NoError(t, parseErr)
				task, err = OpenAIImagesRequestToTask(parsed, body)
			}
			require.NoError(t, err)
			for _, advanced := range []bool{false, true} {
				resetOpenAIAdvancedSchedulerSettingCacheForTest()
				t.Cleanup(resetOpenAIAdvancedSchedulerSettingCacheForTest)
				parent, excel, _ := excelResourceAccounts()
				gid := int64(91909)
				excel.GroupIDs = []int64{gid}
				excel.Credentials = excelImageAccountFixture().Credentials
				native := Account{ID: 91910, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Priority: -1, Concurrency: 2, GroupIDs: []int64{gid}, Credentials: map[string]any{"api_key": "fixture", "openai_capabilities": []any{"images_generations", "images_edits", "responses"}}}
				repo := &schedulerTestOpenAIAccountRepo{accounts: []Account{*parent, *excel, native}}
				scheduler := &OpenAIGatewayService{accountRepo: repo, rateLimitService: newExcelTestRateLimiter(t, repo), cfg: &config.Config{}, cache: &schedulerTestGatewayCache{sessionBindings: map[string]int64{}}, concurrencyService: NewConcurrencyService(&excelSharedSlotCache{active: map[int64]int{}})}
				if advanced {
					scheduler.rateLimitService = newOpenAIAdvancedSchedulerRateLimitService("true")
				}
				requirements := NewOpenAIImageSchedulingRequirements(task, "", false, nil)
				selected, _, plan, selectErr := scheduler.SelectAccountWithSchedulerForImageTask(context.Background(), &gid, "", "gpt-image-2", nil, requirements)
				require.NoError(t, selectErr)
				require.Equal(t, excel.ID, selected.Account.ID)
				require.Equal(t, OpenAIImageProtocolExcel, plan.Upstream)
				selected.ReleaseFunc()
				_, routeErr := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: &native})
				require.ErrorContains(t, routeErr, "50MB")
				repo.accounts = []Account{native}
				_, _, _, selectErr = scheduler.SelectAccountWithSchedulerForImageTask(context.Background(), &gid, "", "gpt-image-2", nil, requirements)
				require.Error(t, selectErr)
				small := excelImageTaskFixture()
				small.Endpoint = openAIImagesEditsEndpoint
				small.Uploads = []OpenAIImagesUpload{excelCollageTestUpload(t, 1, 1, color.Black)}
				ordinary, _, _, ordinaryErr := scheduler.SelectAccountWithSchedulerForImageTask(context.Background(), &gid, "", "gpt-image-2", nil, NewOpenAIImageSchedulingRequirements(small, "", false, nil))
				require.NoError(t, ordinaryErr)
				require.Equal(t, native.ID, ordinary.Account.ID)
				ordinary.ReleaseFunc()
			}
			plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: excelImageAccountFixture()})
			require.NoError(t, err)
			_, err = svc.ForwardOpenAIImageByRoute(c.Request.Context(), c, excelImageAccountFixture(), task, plan, "")
			require.NoError(t, err)
			require.Equal(t, 1, transport.calls)
			plan.Upstream = OpenAIImageProtocolImages
			_, err = svc.ForwardOpenAIImageByRoute(c.Request.Context(), c, &Account{Type: AccountTypeAPIKey}, task, plan, "")
			require.ErrorContains(t, err, "50MB")
			require.Equal(t, 1, transport.calls)
		})
	}
}
