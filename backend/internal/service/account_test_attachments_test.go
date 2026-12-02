//go:build unit

package service

import (
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func accountAttachmentURL(mime string, data []byte) string {
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
}
func accountAttachmentText(name, body string) AccountTestTextFile {
	return AccountTestTextFile{Filename: name, FileData: accountAttachmentURL("text/plain", []byte(body))}
}

func TestNormalizeAccountTestGeminiImageOptions(t *testing.T) {
	for _, tc := range []struct {
		name, ratio, size, wantRatio, wantSize, wantError string
	}{
		{"default", "", "", "", "", ""},
		{"whitespace", " \n ", "\t", "", "", ""},
		{"lowercase", " 16:9 ", " 2k ", "16:9", "2K", ""},
		{"smallest", "1:8", "512", "1:8", "512", ""},
		{"largest", "8:1", "4k", "8:1", "4K", ""},
		{"bad_ratio", "10:1", "", "", "", "invalid gemini_aspect_ratio"},
		{"pixels", "1:1", "512px", "", "", "invalid gemini_image_size"},
		{"openai_size", "1:1", "1024x1024", "", "", "invalid gemini_image_size"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ratio, size, err := NormalizeAccountTestGeminiImageOptions(tc.ratio, tc.size)
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantRatio, ratio)
			require.Equal(t, tc.wantSize, size)
		})
	}
}

func TestAccountAttachmentsGeminiImageOptionsPayload(t *testing.T) {
	for _, image := range []string{"", "data:image/png;base64,YQ=="} {
		for _, tc := range []struct {
			name, model, ratio, size, wantRatio, wantSize string
		}{
			{"default", "gemini-2.5-flash-image", "", "", "1:1", ""},
			{"explicit", "models/GEMINI-3-PRO-IMAGE-PREVIEW-VIP", "16:9", "2k", "16:9", "2K"},
			{"small", "gemini-3.1-flash-image", "1:8", "512", "1:8", "512"},
			{"lite_default", "gemini-3.1-flash-lite-image", "1:1", "", "1:1", ""},
		} {
			t.Run(tc.name+"/"+image, func(t *testing.T) {
				payload, err := accountTestGeminiPayload(tc.model, "draw", AccountTestOptions{
					GeminiAspectRatio: tc.ratio, GeminiImageSize: tc.size, ImageDataURL: image,
					ImageSize: "2048x1024", Quality: "high", OutputFormat: "webp",
				})
				require.NoError(t, err)
				config := gjson.GetBytes(payload, "generationConfig.imageConfig")
				require.Equal(t, tc.wantRatio, config.Get("aspectRatio").String())
				require.Equal(t, tc.wantSize, config.Get("imageSize").String())
				require.Equal(t, tc.wantSize != "", config.Get("imageSize").Exists())
				require.JSONEq(t, `["TEXT","IMAGE"]`, gjson.GetBytes(payload, "generationConfig.responseModalities").Raw)
				require.Equal(t, "draw", gjson.GetBytes(payload, "contents.0.parts.0.text").String())
				require.Equal(t, image != "", gjson.GetBytes(payload, "contents.0.parts.1.inlineData").Exists())
				for _, key := range []string{"image_size", "quality", "output_format", "gemini_aspect_ratio", "gemini_image_size"} {
					require.False(t, gjson.GetBytes(payload, key).Exists(), key)
				}
			})
		}
	}
}

func TestAccountAttachmentsCompatibilityAndCounts(t *testing.T) {
	image := accountAttachmentURL("image/png", []byte("image"))
	for _, opts := range []AccountTestOptions{{ImageDataURL: image}, {ImageDataURL: "invalid", ImageDataURLs: []string{image}}, {ImageDataURL: image, ImageDataURLs: []string{}}} {
		images, _, err := validateAccountTestAttachments(opts)
		require.NoError(t, err)
		require.Equal(t, []string{image}, images)
	}
	for _, kind := range []string{"images", "text", "mixed"} {
		for _, count := range []int{16, 17} {
			t.Run(kind+"/"+strconv.Itoa(count), func(t *testing.T) {
				opts := AccountTestOptions{}
				for i := 0; i < count; i++ {
					if kind == "images" || (kind == "mixed" && i%2 == 0) {
						opts.ImageDataURLs = append(opts.ImageDataURLs, image)
					} else {
						opts.TextFiles = append(opts.TextFiles, accountAttachmentText("empty.txt", " "))
					}
				}
				_, _, err := validateAccountTestAttachments(opts)
				if count == 16 {
					require.NoError(t, err)
				} else {
					require.ErrorContains(t, err, "16")
				}
			})
		}
	}
}

func TestAccountAttachmentsTextSafety(t *testing.T) {
	for _, mimeType := range []string{"application/json", "text/markdown", "text/yaml", "application/yaml", "application/x-yaml", "application/xml", "text/plain;charset=UTF-8"} {
		_, files, err := validateAccountTestAttachments(AccountTestOptions{TextFiles: []AccountTestTextFile{{Filename: "notes.yaml", FileData: accountAttachmentURL(mimeType, []byte("name: 你好"))}}})
		require.NoError(t, err, mimeType)
		require.Len(t, files, 1)
	}
	for _, ext := range []string{"json", "md", "txt", "csv", "log", "yaml", "yml", "xml"} {
		_, files, err := validateAccountTestAttachments(AccountTestOptions{TextFiles: []AccountTestTextFile{accountAttachmentText("中文."+ext, "资料：你好")}})
		require.NoError(t, err)
		require.Len(t, files, 1)
		require.Equal(t, "资料：你好", string(files[0].Data))
	}
	for _, file := range []AccountTestTextFile{
		accountAttachmentText("file.pdf", "plain text"), accountAttachmentText("file.exe", "plain text"),
		accountAttachmentText("file.txt", "%PDF-1.7\nbody"), accountAttachmentText("file.txt", "\ufeff \n%PDF-1.7\nbody"), accountAttachmentText("file.txt", string([]byte{0xff, 0xfe})), accountAttachmentText("file.txt", "a\x00b"),
		{Filename: "file.txt", FileData: "https://example.invalid/file.txt"},
		{Filename: "file.txt", FileData: "data:application/octet-stream;base64,YQ=="},
		{Filename: "file.txt", FileData: "data:text/plain;charset=iso-8859-1;base64,YQ=="},
		{Filename: "file.txt", FileData: "data:text/plain;base64,!!!!"},
	} {
		_, _, err := validateAccountTestAttachments(AccountTestOptions{TextFiles: []AccountTestTextFile{file}})
		require.Error(t, err, "%+v", file)
	}
	_, files, err := validateAccountTestAttachments(AccountTestOptions{TextFiles: []AccountTestTextFile{accountAttachmentText("empty.txt", "")}})
	require.NoError(t, err)
	require.Empty(t, files)
	for _, size := range []int{64 << 10, (64 << 10) + 1} {
		_, _, err := validateAccountTestAttachments(AccountTestOptions{TextFiles: []AccountTestTextFile{accountAttachmentText("a.txt", strings.Repeat("a", size/2)), accountAttachmentText("b.txt", strings.Repeat("b", size-size/2))}})
		if size == 64<<10 {
			require.NoError(t, err)
		} else {
			require.ErrorContains(t, err, "64 KiB")
		}
	}
}

func TestAccountAttachmentsBOMTextSafety(t *testing.T) {
	for index, body := range []string{"\ufeffa\x00b", "\ufeff%PDF-1.7\nbody", "\ufeff \n%PDF-1.7\nbody"} {
		t.Run("rejected/"+strconv.Itoa(index), func(t *testing.T) {
			_, _, err := validateAccountTestAttachments(AccountTestOptions{TextFiles: []AccountTestTextFile{accountAttachmentText("notes.txt", body)}})
			require.Error(t, err, "body %q", body)
		})
	}
	for _, tc := range []struct{ filename, mime, body string }{
		{"notes.json", "application/json", "\ufeff{\"说明\":\"你好\"}"},
		{"notes.md", "text/markdown", "\ufeff# 资料\n你好"},
		{"notes.txt", "text/plain", "\ufeff资料：你好"},
	} {
		t.Run(tc.filename, func(t *testing.T) {
			_, files, err := validateAccountTestAttachments(AccountTestOptions{TextFiles: []AccountTestTextFile{{Filename: tc.filename, FileData: accountAttachmentURL(tc.mime, []byte(tc.body))}}})
			require.NoError(t, err)
			require.Len(t, files, 1)
			require.Equal(t, tc.filename, files[0].FileName)
			require.Equal(t, tc.mime, files[0].ContentType)
			require.Equal(t, tc.body, string(files[0].Data))
		})
	}
}

func TestAccountAttachmentsImageBudgets(t *testing.T) {
	image := accountAttachmentURL("image/png", []byte(strings.Repeat("a", 6<<20)))
	_, _, err := validateAccountTestAttachments(AccountTestOptions{ImageDataURLs: []string{image, image, image, image}})
	require.NoError(t, err)
	_, _, err = validateAccountTestAttachments(AccountTestOptions{ImageDataURLs: []string{image, image, image, image, accountAttachmentURL("image/png", []byte("a"))}})
	require.ErrorContains(t, err, "24 MiB")
	_, _, err = validateAccountTestAttachments(AccountTestOptions{ImageDataURL: accountAttachmentURL("image/png", []byte(strings.Repeat("a", (6<<20)+1)))})
	require.ErrorContains(t, err, "6 MiB")
	for _, value := range []string{"", accountAttachmentURL("image/svg+xml", []byte("svg")), "https://example.invalid/a.png"} {
		_, _, err = validateAccountTestAttachments(AccountTestOptions{ImageDataURLs: []string{value}})
		require.Error(t, err)
	}
}

func TestAccountTestImageSizePayloads(t *testing.T) {
	account := testAccountImageModeAPIKey([]any{"images_generations", "images_edits"})
	image := accountAttachmentURL("image/png", testFireFlyPNGBytes(t))
	for _, protocol := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		for _, size := range []string{"", "auto", "1024x1024", "2048x2048", "4096x4096", "1152x2048", "2048x1152", " 3000x2000 "} {
			for _, attachment := range []string{"none", "image", "text", "both"} {
				t.Run(string(protocol)+"/"+size+"/"+attachment, func(t *testing.T) {
					opts := AccountTestOptions{ImageSize: size}
					if attachment == "image" || attachment == "both" {
						opts.ImageDataURL = image
					}
					if attachment == "text" || attachment == "both" {
						opts.TextFiles = []AccountTestTextFile{accountAttachmentText("notes.txt", "reference")}
					}
					task, body, err := buildAccountTestOpenAIImageTask(account, "gpt-image-2", "draw", protocol, opts)
					require.NoError(t, err)
					want := strings.TrimSpace(size)
					if want == "" {
						want = "auto"
					}
					require.Equal(t, want, task.Size)
					if protocol == OpenAIImageProtocolResponses {
						require.Equal(t, want, gjson.GetBytes(body, "tools.0.size").String())
					} else if attachment == "none" {
						require.Equal(t, want, gjson.GetBytes(body, "size").String())
					} else {
						require.Contains(t, string(body), "name=\"size\"\r\n\r\n"+want+"\r\n")
					}
				})
			}
		}
		// Older callers can omit options entirely.
		task, _, err := buildAccountTestOpenAIImageTask(account, "gpt-image-2", "draw", protocol)
		require.NoError(t, err)
		require.Equal(t, "auto", task.Size)
	}
}

func TestAccountTestImageOutputPayloads(t *testing.T) {
	account := testAccountImageModeAPIKey([]any{"images_generations", "images_edits"})
	for _, protocol := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
		for _, quality := range []string{"", "auto", "low", "medium", "high", "xhigh", "max"} {
			for _, format := range []string{"", "png", "jpeg", "webp"} {
				for _, attachment := range []string{"none", "image", "text", "both"} {
					t.Run(string(protocol)+"/"+quality+"/"+format+"/"+attachment, func(t *testing.T) {
						opts := AccountTestOptions{Quality: quality, OutputFormat: format}
						if attachment == "image" || attachment == "both" {
							opts.ImageDataURL = accountAttachmentURL("image/png", testFireFlyPNGBytes(t))
						}
						if attachment == "text" || attachment == "both" {
							opts.TextFiles = []AccountTestTextFile{accountAttachmentText("notes.txt", "reference")}
						}
						task, body, err := buildAccountTestOpenAIImageTask(account, "gpt-image-2.5-flare", "draw", protocol, opts)
						require.NoError(t, err)
						wantQuality, wantFormat, err := NormalizeAccountTestImageOutput(quality, format)
						require.NoError(t, err)
						require.Equal(t, wantQuality, task.Quality)
						require.Equal(t, wantFormat, task.OutputFormat)
						for field, want := range map[string]string{"quality": wantQuality, "output_format": wantFormat} {
							if protocol == OpenAIImageProtocolResponses {
								require.Equal(t, want, gjson.GetBytes(body, "tools.0."+field).String())
							} else if attachment == "none" {
								require.Equal(t, want, gjson.GetBytes(body, field).String())
							} else {
								require.Contains(t, string(body), "name=\""+field+"\"\r\n\r\n"+want+"\r\n")
							}
						}
					})
				}
			}
		}
		for _, opts := range []AccountTestOptions{{Quality: "ultra"}, {OutputFormat: "bmp"}} {
			_, _, err := buildAccountTestOpenAIImageTask(account, "gpt-image-2", "draw", protocol, opts)
			require.Error(t, err)
		}
		task, _, err := buildAccountTestOpenAIImageTask(account, "gpt-image-2", "draw", protocol)
		require.NoError(t, err)
		require.Equal(t, "auto", task.Quality)
		require.Equal(t, "png", task.OutputFormat)
	}
}

func TestNormalizeAccountTestImageSize(t *testing.T) {
	for _, size := range []string{"large", "0x1024", "1024X1024", "-1x1024", "1024x1.5", "1024x", "1024x1024x1024"} {
		t.Run(size, func(t *testing.T) {
			_, err := NormalizeAccountTestImageSize(size)
			require.ErrorContains(t, err, "invalid image_size")
			for _, protocol := range []OpenAIImageProtocol{OpenAIImageProtocolImages, OpenAIImageProtocolResponses} {
				_, _, err := buildAccountTestOpenAIImageTask(nil, "gpt-image-2", "draw", protocol, AccountTestOptions{ImageSize: size})
				require.ErrorContains(t, err, "invalid image_size")
			}
		})
	}
}

func TestAccountAttachmentsProtocolPayloads(t *testing.T) {
	first := testFireFlyPNGBytes(t)
	second := append(append([]byte(nil), first...), []byte("second")...)
	images := []string{accountAttachmentURL("image/png", first), accountAttachmentURL("image/png", second)}
	opts := AccountTestOptions{ImageDataURLs: images, TextFiles: []AccountTestTextFile{accountAttachmentText("notes.md", "你好")}}
	account := testAccountImageModeAPIKey([]any{"images_generations", "images_edits"})
	task, body, err := buildAccountTestOpenAIImageTask(account, "gpt-image-2", "draw", OpenAIImageProtocolResponses, opts)
	require.NoError(t, err)
	require.NotNil(t, task)
	content := gjson.GetBytes(body, "input.0.content").Array()
	require.Len(t, content, 4)
	require.Equal(t, images[0], content[1].Get("image_url").String())
	require.Equal(t, images[1], content[2].Get("image_url").String())
	require.Equal(t, "input_file", content[3].Get("type").String())
	for _, withImages := range []bool{false, true} {
		current := opts
		if !withImages {
			current.ImageDataURLs = nil
		}
		task, _, err = buildAccountTestOpenAIImageTask(account, "gpt-image-2", "draw", OpenAIImageProtocolImages, current)
		require.NoError(t, err)
		classified, files, err := classifyOpenAIResponsesImagesReferences(task)
		require.NoError(t, err)
		require.Len(t, files, 1)
		require.Equal(t, "你好", files[0].Content)
		if withImages {
			require.Len(t, classified, 2)
			require.Equal(t, first, classified[0].Upload.Data)
			require.Equal(t, second, classified[1].Upload.Data)
		} else {
			require.Empty(t, classified)
		}
	}
	jsonAccount := testAccountImageModeAPIKey([]any{"images_generations"})
	_, body, err = buildAccountTestOpenAIImageTask(jsonAccount, "gpt-image-2", "draw", OpenAIImageProtocolImages, AccountTestOptions{ImageDataURLs: images})
	require.NoError(t, err)
	require.Equal(t, images[0], gjson.GetBytes(body, "image.0").String())
	require.Equal(t, images[1], gjson.GetBytes(body, "image.1").String())
	body, err = accountTestGeminiPayload("gemini-2.5-flash-image", "draw", opts)
	require.NoError(t, err)
	parts := gjson.GetBytes(body, "contents.0.parts").Array()
	require.Len(t, parts, 3)
	require.Equal(t, base64.StdEncoding.EncodeToString(first), parts[1].Get("inlineData.data").String())
	require.Equal(t, base64.StdEncoding.EncodeToString(second), parts[2].Get("inlineData.data").String())
	require.Equal(t, "draw\n\n--- notes.md ---\n你好", parts[0].Get("text").String())
}

func TestAccountAttachmentsGeminiTextBudgets(t *testing.T) {
	for _, count := range []int{16, 17} {
		opts := AccountTestOptions{}
		for i := 0; i < count; i++ {
			opts.TextFiles = append(opts.TextFiles, accountAttachmentText("notes.txt", "notes"))
		}
		body, err := accountTestGeminiPayload("gemini-2.5-flash-image", "draw", opts)
		if count == 17 {
			require.ErrorContains(t, err, "16")
			continue
		}
		require.NoError(t, err)
		require.Len(t, gjson.GetBytes(body, "contents.0.parts").Array(), 1)
		require.Equal(t, "draw"+strings.Repeat("\n\n--- notes.txt ---\nnotes", count), gjson.GetBytes(body, "contents.0.parts.0.text").String())
	}
	_, err := accountTestGeminiPayload("gemini-2.5-flash-image", "draw", AccountTestOptions{TextFiles: []AccountTestTextFile{accountAttachmentText("notes.txt", "%PDF-1.7\n")}})
	require.Error(t, err)
}

func TestAccountAttachmentsGrokDiscardsValidatedText(t *testing.T) {
	account := &Account{ID: 24, Platform: PlatformGrok, Type: AccountTypeOAuth, Concurrency: 1, Credentials: map[string]any{"access_token": "test-token", "refresh_token": "test-refresh", "expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}}
	repo := &mockAccountRepoForGemini{accountsByID: map[int64]*Account{24: account}}
	upstream := &httpUpstreamRecorder{resp: &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"data":[{"b64_json":"QUJD","mime_type":"image/png"}]}`))}}
	svc := &AccountTestService{accountRepo: repo, grokTokenProvider: NewGrokTokenProvider(repo, nil), httpUpstream: upstream}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", "/test", nil)
	image := minimalAccountTestPNGDataURL(8, 8)
	err := svc.TestAccountConnection(c, 24, "grok-imagine-image", "draw", "image", AccountTestOptions{ImageDataURL: "invalid legacy", ImageDataURLs: []string{image}, TextFiles: []AccountTestTextFile{accountAttachmentText("notes.txt", "reference notes")}})
	require.NoError(t, err)
	require.Equal(t, "draw", gjson.GetBytes(upstream.lastBody, "prompt").String())
	require.NotContains(t, string(upstream.lastBody), "reference notes")
	require.NotEmpty(t, gjson.GetBytes(upstream.lastBody, "image.url").String())
}

func TestAccountAttachmentsGrokRejectsBeforeUpstream(t *testing.T) {
	image := accountAttachmentURL("image/png", []byte("image"))
	for _, opts := range []AccountTestOptions{{ImageDataURLs: []string{image, image}}, {TextFiles: []AccountTestTextFile{accountAttachmentText("bad.txt", "%PDF-1.7\n")}}} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest("POST", "/test", nil)
		err := (&AccountTestService{}).testGrokAccountConnection(c, &Account{}, "", "draw", "image", opts)
		require.Error(t, err)
		require.NotContains(t, recorder.Body.String(), "HTTP upstream not configured")
	}
}
