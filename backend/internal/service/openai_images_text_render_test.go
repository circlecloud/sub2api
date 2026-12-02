package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"image/png"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"golang.org/x/image/font/opentype"
)

func TestOpenAITextFontResourceProvenance(t *testing.T) {
	data, err := openAITextFontResources.ReadFile("imagefonts/NotoSansCJKsc-Regular.otf")
	require.NoError(t, err)
	sum := sha256.Sum256(data)
	require.Equal(t, "2c76254f6fc379fddfce0a7e84fb5385bb135d3e399294f6eeb6680d0365b74b", hex.EncodeToString(sum[:]))
	license, err := openAITextFontResources.ReadFile("imagefonts/LICENSE")
	require.NoError(t, err)
	require.Contains(t, string(license), "SIL OPEN FONT LICENSE Version 1.1")
	require.Contains(t, string(license), "© 2014-2021 Adobe")
}

func TestOpenAITextRenderLayoutAndPNG(t *testing.T) {
	f, err := loadOpenAITextFont()
	require.NoError(t, err)
	face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: 32, DPI: 72})
	require.NoError(t, err)
	defer face.Close()
	source := "商品名称：蓝色水杯\n{\"价格\":129,\"描述\":\"中文测试\"}\n" + strings.Repeat("长", 100)
	lines, err := layoutOpenAIText(context.Background(), f, face, source)
	require.NoError(t, err)
	require.Equal(t, strings.ReplaceAll(source, "\n", ""), strings.Join(lines, ""))
	require.Greater(t, len(lines), 3)
	uploads, err := renderOpenAITextReferences(context.Background(), []fireFlyTextFileReference{{FileName: "商品.json", Content: source}}, 9)
	require.NoError(t, err)
	require.Len(t, uploads, 1)
	image, err := png.Decode(bytes.NewReader(uploads[0].Data))
	require.NoError(t, err)
	require.Equal(t, 1536, image.Bounds().Dx())
	require.Equal(t, 2048, image.Bounds().Dy())
	black := 0
	for y := 130; y < 190; y++ {
		for x := 64; x < 500; x++ {
			r, g, b, _ := image.At(x, y).RGBA()
			if r < 0x8000 && g < 0x8000 && b < 0x8000 {
				black++
			}
		}
	}
	require.Greater(t, black, 100, "Chinese body glyphs must actually be rendered")
	again, err := renderOpenAITextReferences(context.Background(), []fireFlyTextFileReference{{FileName: "商品.json", Content: source}}, 9)
	require.NoError(t, err)
	require.Equal(t, uploads, again)
	require.Equal(t, "ab", openAITextReferenceTitle("a\n\x00\u202eb"))
	require.Len(t, []rune(openAITextReferenceTitle(strings.Repeat("中", 100))), 32)
}

func TestOpenAITextRenderBudgets(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		images        int
		message       string
	}{
		{"bytes", strings.Repeat("a", openAITextMaxBytes+1), 1, "64 KiB"},
		{"pages", strings.Repeat("a\n", openAITextLinesPerPage*4), 1, "4 pages"},
		{"full images", "hello", 16, "16 reference"},
		{"combined images", strings.Repeat("a\n", openAITextLinesPerPage), 15, "16 total"},
		{"missing glyph", "\U0010ffff", 1, "U+10FFFF"},
		{"invalid utf8", string([]byte{255}), 1, "UTF-8"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			uploads, err := renderOpenAITextReferences(context.Background(), []fireFlyTextFileReference{{FileName: "a.txt", Content: tc.content}}, tc.images)
			require.Nil(t, uploads)
			require.ErrorContains(t, err, tc.message)
			var local *OpenAIImagesTextRenderError
			require.ErrorAs(t, err, &local)
			require.Equal(t, 400, local.StatusCode)
			var upstream *OpenAIImagesUpstreamError
			require.False(t, errors.As(err, &upstream))
		})
	}
	runOpenAITextRenderPageBudget(t, "single page", 15, 1)
	uploads, err := renderOpenAITextReferences(context.Background(), []fireFlyTextFileReference{{Content: "first"}, {Content: "second"}}, 14)
	require.NoError(t, err)
	require.Len(t, uploads, 2)
	require.Equal(t, "text-reference-2-1.png", uploads[1].FileName)
	require.NoError(t, checkOpenAITextRequestBudget(openAITextMaxRequestBytes))
	require.Error(t, checkOpenAITextRequestBudget(openAITextMaxRequestBytes+1))
	writer := &openAITextPNGWriter{ctx: context.Background(), remaining: 8}
	_, err = writer.Write(make([]byte, 8))
	require.NoError(t, err)
	_, err = writer.Write([]byte{1})
	require.ErrorContains(t, err, "8 MiB")
}

func runOpenAITextRenderPageBudget(t *testing.T, content string, images, pages int) {
	t.Helper()
	uploads, err := renderOpenAITextReferences(context.Background(), []fireFlyTextFileReference{{Content: content}}, images)
	require.NoError(t, err)
	require.Len(t, uploads, pages)
}

func TestOpenAITextConfiguredRequestBudget(t *testing.T) {
	svc := &OpenAIGatewayService{cfg: &config.Config{}}
	require.Equal(t, openAITextMaxRequestBytes, svc.openAITextRequestLimit())
	svc.cfg.Gateway.MaxBodySize = 1024
	require.Equal(t, 1024, svc.openAITextRequestLimit())
	svc.cfg.Server.MaxRequestBodySize = 512
	require.Equal(t, 512, svc.openAITextRequestLimit())
	require.NoError(t, checkOpenAITextRequestBudget(512, svc.openAITextRequestLimit()))
	require.ErrorContains(t, checkOpenAITextRequestBudget(513, svc.openAITextRequestLimit()), "512 byte")
	task := textReferenceBridgeTask()
	_, _, err := svc.buildOpenAIImageImagesUpstreamBody(context.Background(), task, task.ToImagesRequest(), "mapped", true)
	var local *OpenAIImagesTextRenderError
	require.ErrorAs(t, err, &local)
	require.Contains(t, err.Error(), "512 byte")
	// An enabled account without text still uses the original unbounded-by-this-
	// feature path; its inbound request already passed the normal gateway limit.
	task.referenceInputs = task.referenceInputs[:1]
	_, _, err = svc.buildOpenAIImageImagesUpstreamBody(context.Background(), task, task.ToImagesRequest(), "mapped", true)
	require.NoError(t, err)
}

func TestOpenAITextSerializationBudgetsAndErrorPrivacy(t *testing.T) {
	var destination bytes.Buffer
	writer := &openAITextRequestWriter{ctx: context.Background(), dst: &destination, remaining: 3}
	_, err := writer.Write([]byte("abc"))
	require.NoError(t, err)
	_, err = writer.Write([]byte("d"))
	require.ErrorContains(t, err, "serialized request size limit")
	require.Equal(t, "abc", destination.String())
	require.Same(t, err, openAITextSerializationError(err))
	local := openAITextSerializationError(errors.New("private attachment data"))
	var typed *OpenAIImagesTextRenderError
	require.ErrorAs(t, local, &typed)
	require.Equal(t, 500, typed.StatusCode)
	require.NotContains(t, local.Error(), "private")
	_, err = renderOpenAITextReferences(context.Background(), []fireFlyTextFileReference{{Content: strings.Repeat("a", openAITextMaxBytes)}}, 1)
	require.ErrorContains(t, err, "4 pages")
	require.NotContains(t, err.Error(), "64 KiB")
	pngWriter := &openAITextPNGWriter{ctx: context.Background(), remaining: openAITextMaxPNGBytes}
	_, err = pngWriter.Write(make([]byte, openAITextMaxPNGBytes))
	require.NoError(t, err)
	_, err = pngWriter.Write([]byte{1})
	require.ErrorContains(t, err, "8 MiB")
}

func TestOpenAITextRenderCancellationAndConcurrency(t *testing.T) {
	require.Equal(t, 2, cap(openAITextRenderSlots))
	openAITextRenderSlots <- struct{}{}
	openAITextRenderSlots <- struct{}{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := renderOpenAITextReferences(ctx, []fireFlyTextFileReference{{Content: "中文"}}, 1)
	<-openAITextRenderSlots
	<-openAITextRenderSlots
	require.ErrorIs(t, err, context.Canceled)
	_, err = renderOpenAITextReferences(ctx, []fireFlyTextFileReference{{Content: "中文"}}, 1)
	require.ErrorIs(t, err, context.Canceled)
	writer := &openAITextPNGWriter{ctx: ctx, remaining: 1024}
	_, err = writer.Write([]byte{1})
	require.ErrorIs(t, err, context.Canceled)
}

type textReferenceTestPart struct {
	name, file string
	data       []byte
}

func readTextReferenceTestParts(t *testing.T, body []byte, contentType string) []textReferenceTestPart {
	t.Helper()
	_, params, err := mime.ParseMediaType(contentType)
	require.NoError(t, err)
	reader := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	var parts []textReferenceTestPart
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		data, err := io.ReadAll(part)
		require.NoError(t, err)
		parts = append(parts, textReferenceTestPart{part.FormName(), part.FileName(), data})
	}
	return parts
}

func textReferenceBridgeTask() *OpenAIImageTask {
	return &OpenAIImageTask{Downstream: OpenAIImageProtocolResponses, Model: "gpt-image-2", RequestModel: "gpt-image-2", Prompt: "请编辑产品", Endpoint: openAIImagesEditsEndpoint, N: 1, referenceInputs: []openAIReferenceInput{
		{FieldName: "image", Value: "data:image/png;base64,aW1hZ2U="},
		{FieldName: "file", Upload: &OpenAIImagesUpload{FieldName: "file", FileName: "商品.json", ContentType: "application/json", Data: []byte(`{"商品":"蓝色杯子"}`)}},
	}}
}

func TestOpenAITextReferenceBridgeSwitchAndRetry(t *testing.T) {
	svc := &OpenAIGatewayService{}
	task := textReferenceBridgeTask()
	for _, enabled := range []bool{false, true, true, false} {
		parsed := task.ToImagesRequest()
		body, ct, err := svc.buildOpenAIImageImagesUpstreamBody(context.Background(), task, parsed, "mapped-model", enabled)
		require.NoError(t, err)
		parts := readTextReferenceTestParts(t, body, ct)
		fileCount := 0
		for _, part := range parts {
			if part.name == "model" {
				require.Equal(t, "mapped-model", string(part.data))
			}
			if part.name == "prompt" {
				require.Contains(t, string(part.data), task.Prompt)
				if enabled {
					require.NotContains(t, string(part.data), "蓝色杯子")
					require.Contains(t, string(part.data), openAITextReferenceNote)
				} else {
					require.Equal(t, task.Prompt, string(part.data))
				}
			}
			if part.file != "" {
				fileCount++
				if fileCount == 1 {
					require.Equal(t, []byte("image"), part.data)
				} else {
					_, err := png.Decode(bytes.NewReader(part.data))
					require.NoError(t, err)
				}
			}
		}
		if enabled {
			require.Equal(t, 2, fileCount)
		} else {
			require.Equal(t, 1, fileCount)
		}
		require.Equal(t, textReferenceBridgeTask(), task, "retry must retain original files, images, prompt and model")
	}
	task.referenceInputs = task.referenceInputs[1:]
	body, ct, err := svc.buildOpenAIImageImagesUpstreamBody(context.Background(), task, task.ToImagesRequest(), "mapped", true)
	require.NoError(t, err)
	require.Equal(t, "application/json", ct)
	require.NotContains(t, string(body), "蓝色杯子")
	task = textReferenceBridgeTask()
	task.referenceInputs = task.referenceInputs[:1]
	body, ct, err = svc.buildOpenAIImageImagesUpstreamBody(context.Background(), task, task.ToImagesRequest(), "mapped", true)
	require.NoError(t, err)
	require.NotContains(t, string(body), openAITextReferenceNote)
	require.NotEmpty(t, ct)
}

func TestOpenAITextReferenceNativePreservesParts(t *testing.T) {
	fields := []openAIImagesMultipartTestField{{name: "model", value: "gpt-image-2"}, {name: "prompt", value: "first"}, {name: "prompt", value: "second"}, {name: "vendor_option", value: "one"}, {name: "vendor_option", value: "two"}}
	files := []openAIImagesMultipartTestFile{{fieldName: "image", fileName: "original.png", contentType: "image/png", data: []byte("original")}, {fieldName: "mask", fileName: "mask.png", contentType: "image/png", data: []byte("mask")}, {fieldName: "files[]", fileName: "资料.txt", contentType: "text/plain", data: []byte("资料中文")}}
	body, ct := buildOpenAIImagesMultipartTestBodyOrdered(t, fields, files)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, openAIImagesEditsEndpoint, bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", ct)
	parsed, err := (&OpenAIGatewayService{}).ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)
	original := append([]byte(nil), body...)
	for _, enabled := range []bool{false, true} {
		result, resultCT, err := (&OpenAIGatewayService{}).buildOpenAIImageImagesUpstreamBody(context.Background(), nil, parsed, "mapped", enabled)
		require.NoError(t, err)
		parts := readTextReferenceTestParts(t, result, resultCT)
		var prompts, options []string
		var names []string
		for _, part := range parts {
			switch part.name {
			case "prompt":
				prompts = append(prompts, string(part.data))
			case "vendor_option":
				options = append(options, string(part.data))
			}
			if part.file != "" {
				names = append(names, part.file)
				switch part.file {
				case "original.png":
					require.Equal(t, []byte("original"), part.data)
				case "mask.png":
					require.Equal(t, []byte("mask"), part.data)
				}
			}
		}
		require.Equal(t, []string{"one", "two"}, options)
		require.Len(t, prompts, 2)
		if enabled {
			require.Contains(t, prompts[0], "first\n\n"+openAITextReferenceNote)
			require.Equal(t, []string{"original.png", "mask.png", "text-reference-1-1.png"}, names)
		} else {
			require.Equal(t, []string{"first", "second"}, prompts)
			require.Equal(t, []string{"original.png", "mask.png"}, names)
		}
		require.Equal(t, original, parsed.Body)
	}
}

func TestOpenAITextNativeInlineTextAndUnknownHeaders(t *testing.T) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	require.NoError(t, writer.WriteField("model", "gpt-image-2"))
	require.NoError(t, writer.WriteField("prompt", "edit"))
	require.NoError(t, writer.WriteField("response_format", "url"))
	require.NoError(t, writer.WriteField("file", "data:text/plain;base64,"+base64.StdEncoding.EncodeToString([]byte("内联资料"))))
	header := make(textproto.MIMEHeader)
	header.Set("Content-Disposition", `form-data; name="image"; filename="source.png"`)
	header.Set("Content-Type", "image/png")
	header["X-Vendor-Header"] = []string{"one", "two"}
	part, err := writer.CreatePart(header)
	require.NoError(t, err)
	_, err = part.Write([]byte("image"))
	require.NoError(t, err)
	header = make(textproto.MIMEHeader)
	header.Set("Content-Disposition", `form-data; name="extension"; filename="opaque.bin"`)
	header.Set("Content-Transfer-Encoding", "quoted-printable")
	part, err = writer.CreatePart(header)
	require.NoError(t, err)
	_, err = part.Write([]byte("raw=3Dvalue"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, openAIImagesEditsEndpoint, nil)
	c.Request.Header.Set("Content-Type", writer.FormDataContentType())
	parsed, err := (&OpenAIGatewayService{}).ParseOpenAIImagesRequest(c, body.Bytes())
	require.NoError(t, err)
	output, ct, err := (&OpenAIGatewayService{}).buildOpenAIImageImagesUpstreamBody(context.Background(), nil, parsed, "gpt-image-9", true)
	require.NoError(t, err)
	require.Equal(t, "url", parsed.ResponseFormat)
	_, params, err := mime.ParseMediaType(ct)
	require.NoError(t, err)
	reader := multipart.NewReader(bytes.NewReader(output), params["boundary"])
	sawPNG := false
	sawExtension := false
	for {
		part, err := reader.NextRawPart()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		data, err := io.ReadAll(part)
		require.NoError(t, err)
		require.NotEqual(t, "file", part.FormName())
		require.NotEqual(t, "response_format", part.FormName())
		if part.FileName() == "source.png" {
			require.Equal(t, []string{"one", "two"}, part.Header.Values("X-Vendor-Header"))
			require.Equal(t, "image", string(data))
		}
		if part.FileName() == "opaque.bin" {
			sawExtension = true
			require.Equal(t, "quoted-printable", part.Header.Get("Content-Transfer-Encoding"))
			require.Equal(t, "raw=3Dvalue", string(data))
		}
		if strings.HasPrefix(part.FileName(), "text-reference-") {
			sawPNG = true
		}
	}
	require.True(t, sawPNG)
	require.True(t, sawExtension)
}

func TestOpenAITextNativeQuotedPrintable(t *testing.T) {
	build := func(encoded bool) (*OpenAIImagesRequest, []byte, string) {
		t.Helper()
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		for _, item := range []struct{ name, filename, contentType, plain, encoded string }{
			{"model", "", "", "gpt-image-2", "gpt-image-2"},
			{"prompt", "", "", "中文=41", "=E4=B8=AD=E6=96=87=3D41"},
			{"file", "reference.txt", "text/plain", "中文", "=E4=B8=AD=E6=96=87"},
			{"image", "source.png", "image/png", "original", "original"},
			{"extension", "opaque.bin", "application/octet-stream", "raw=3Dvalue", "raw=3Dvalue"},
		} {
			header := make(textproto.MIMEHeader)
			header.Set("Content-Disposition", `form-data; name="`+item.name+`"`)
			if item.filename != "" {
				header.Set("Content-Disposition", header.Get("Content-Disposition")+`; filename="`+item.filename+`"`)
			}
			if item.contentType != "" {
				header.Set("Content-Type", item.contentType)
			}
			data := item.plain
			if encoded || item.name == "extension" {
				header.Set("Content-Transfer-Encoding", "Quoted-Printable")
				data = item.encoded
			}
			header["X-Vendor-Header"] = []string{"one", "two"}
			part, err := writer.CreatePart(header)
			require.NoError(t, err)
			_, err = io.WriteString(part, data)
			require.NoError(t, err)
		}
		require.NoError(t, writer.Close())
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, openAIImagesEditsEndpoint, nil)
		c.Request.Header.Set("Content-Type", writer.FormDataContentType())
		parsed, err := (&OpenAIGatewayService{}).ParseOpenAIImagesRequest(c, body.Bytes())
		require.NoError(t, err)
		return parsed, body.Bytes(), writer.FormDataContentType()
	}
	var plainParts []textReferenceTestPart
	for _, encoded := range []bool{false, true} {
		parsed, original, _ := build(encoded)
		_, texts, _, _, err := scanOpenAINativeTextParts(context.Background(), parsed)
		require.NoError(t, err)
		require.Len(t, texts, 1)
		require.Equal(t, "中文", texts[0].Content)
		output, ct, err := (&OpenAIGatewayService{}).buildOpenAINativeTextReferenceBody(context.Background(), parsed, "mapped=41")
		require.NoError(t, err)
		require.Equal(t, original, parsed.Body)
		parts := readTextReferenceTestParts(t, output, ct)
		if !encoded {
			plainParts = parts
		} else {
			require.Equal(t, plainParts, parts, "decoded fields and complete rendered PNG must match plain input")
		}
		require.Equal(t, "mapped=41", string(parts[0].data))
		require.Equal(t, "中文=41\n\n"+openAITextReferenceNote, string(parts[1].data))
		_, params, err := mime.ParseMediaType(ct)
		require.NoError(t, err)
		reader := multipart.NewReader(bytes.NewReader(output), params["boundary"])
		seen := false
		for {
			part, err := reader.NextRawPart()
			if err == io.EOF {
				break
			}
			require.NoError(t, err)
			data, err := io.ReadAll(part)
			require.NoError(t, err)
			if part.FormName() == "prompt" || part.FormName() == "model" {
				require.Empty(t, part.Header.Get("Content-Transfer-Encoding"))
			}
			if part.FormName() == "extension" {
				seen = true
				require.Equal(t, "Quoted-Printable", part.Header.Get("Content-Transfer-Encoding"))
				require.Equal(t, []string{"one", "two"}, part.Header.Values("X-Vendor-Header"))
				require.Equal(t, "raw=3Dvalue", string(data))
			}
		}
		require.True(t, seen)
	}
	for _, field := range []string{"file", "prompt"} {
		t.Run("malformed_"+field, func(t *testing.T) {
			parsed, original, _ := build(true)
			old := "=E4=B8=AD=E6=96=87"
			if field == "prompt" {
				old += "=3D41"
			} else {
				old += "\r\n"
			}
			// A dangling invalid soft line break is rejected by the standard decoder.
			parsed.Body = bytes.Replace(original, []byte(old), []byte("=\rX\r\n"), 1)
			output, ct, err := (&OpenAIGatewayService{}).buildOpenAINativeTextReferenceBody(context.Background(), parsed, "mapped")
			var local *OpenAIImagesTextRenderError
			require.ErrorAs(t, err, &local)
			require.Equal(t, 400, local.StatusCode)
			require.Nil(t, output)
			require.Empty(t, ct)
		})
	}
}

func TestOpenAITextRenderConcurrentComplete(t *testing.T) {
	files := []fireFlyTextFileReference{{FileName: "共享字体.txt", Content: "中文字体共享安全\n" + strings.Repeat("中英文ABC\n", openAITextLinesPerPage)}}
	start := make(chan struct{})
	type result struct {
		uploads []OpenAIImagesUpload
		err     error
	}
	results := make(chan result, 2)
	for i := 0; i < 2; i++ {
		go func() {
			<-start
			uploads, err := renderOpenAITextReferences(context.Background(), files, 1)
			results <- result{uploads, err}
		}()
	}
	close(start)
	first, second := <-results, <-results
	require.NoError(t, first.err)
	require.NoError(t, second.err)
	require.Len(t, first.uploads, 2)
	require.Equal(t, first.uploads, second.uploads)
	for _, upload := range first.uploads {
		decoded, err := png.Decode(bytes.NewReader(upload.Data))
		require.NoError(t, err)
		require.Equal(t, 1536, decoded.Bounds().Dx())
		require.Equal(t, 2048, decoded.Bounds().Dy())
	}
}

func TestOpenAITextReferenceLocalFailureDoesNotCallUpstream(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	account := testOpenAIImageImagesAPIKeyAccount(nil)
	account.Extra = map[string]any{"openai_images_edits_text_as_image": true}
	upstream := &httpUpstreamRecorder{}
	task := textReferenceBridgeTask()
	task.referenceInputs[1].Upload.Data = []byte("\U0010ffff")
	_, err := (&OpenAIGatewayService{httpUpstream: upstream}).ForwardOpenAIImageToImages(context.Background(), c, account, task, "")
	var local *OpenAIImagesTextRenderError
	require.ErrorAs(t, err, &local)
	require.Nil(t, upstream.lastReq)
	var failover *UpstreamFailoverError
	require.False(t, errors.As(err, &failover))
}
