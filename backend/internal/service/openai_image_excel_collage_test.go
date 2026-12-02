package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/png"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/deepteams/webp"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func excelCollageTestUpload(t *testing.T, w, h int, c color.Color) OpenAIImagesUpload {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), image.NewUniform(c), image.Point{}, draw.Src)
	var b bytes.Buffer
	require.NoError(t, png.Encode(&b, img))
	return OpenAIImagesUpload{FieldName: "image", FileName: "input.png", ContentType: "image/png", Data: b.Bytes()}
}

func TestExcelImageCollageLayout(t *testing.T) {
	for _, sizes := range [][]image.Point{
		{{100, 100}, {100, 100}, {100, 100}, {100, 100}},
		{{200, 60}, {40, 180}, {90, 80}, {70, 100}},
		{{2048, 1}, {1, 2048}, {200, 200}},
	} {
		rects, bounds := layoutExcelImageCollage(sizes)
		again, b2 := layoutExcelImageCollage(sizes)
		require.Equal(t, rects, again)
		require.Equal(t, bounds, b2)
		for i, r := range rects {
			require.Equal(t, sizes[i], r.Size())
			require.True(t, r.In(image.Rectangle{Max: bounds}))
			for j := 0; j < i; j++ {
				require.False(t, r.Overlaps(rects[j]))
			}
		}
	}
	_, bounds := layoutExcelImageCollage([]image.Point{{100, 100}, {100, 100}, {100, 100}, {100, 100}})
	require.Equal(t, image.Pt(200, 200), bounds)
}

func TestExcelImageCollageMultipartAndSinglePreservation(t *testing.T) {
	a := excelCollageTestUpload(t, 40, 20, color.RGBA{255, 0, 0, 255})
	b := excelCollageTestUpload(t, 20, 40, color.RGBA{0, 0, 255, 255})
	for _, uploads := range [][]OpenAIImagesUpload{{a}, {a, b}} {
		task := excelImageTaskFixture()
		task.Endpoint = openAIImagesEditsEndpoint
		task.Uploads = uploads
		original := *task
		data, contentType, err := buildExcelImageBody(task, "gpt-image-2", config.DefaultExcelConfig())
		require.NoError(t, err)
		_, params, err := mime.ParseMediaType(contentType)
		require.NoError(t, err)
		reader := multipart.NewReader(bytes.NewReader(data), params["boundary"])
		count := 0
		for {
			part, err := reader.NextPart()
			if err == io.EOF {
				break
			}
			require.NoError(t, err)
			raw, err := io.ReadAll(part)
			require.NoError(t, err)
			if part.FileName() == "" {
				continue
			}
			count++
			require.Equal(t, "image", part.FormName())
			require.Equal(t, "image/webp", part.Header.Get("Content-Type"))
			require.True(t, strings.HasSuffix(part.FileName(), ".webp"))
			require.Equal(t, "RIFF", string(raw[:4]))
			require.Equal(t, "WEBP", string(raw[8:12]))
			if len(uploads) == 1 {
				c, _, err := image.DecodeConfig(bytes.NewReader(raw))
				require.NoError(t, err)
				require.Equal(t, image.Pt(40, 20), image.Pt(c.Width, c.Height))
			} else {
				want, err := composeExcelLabeledUploads(uploads, []string{"图1 · Image 1", "图2 · Image 2"}, excelUploadMaxBytes, encodeExcelUploadImage)
				require.NoError(t, err)
				actualConfig, _, err := image.DecodeConfig(bytes.NewReader(raw))
				require.NoError(t, err)
				wantConfig, _, err := image.DecodeConfig(bytes.NewReader(want.Data))
				require.NoError(t, err)
				require.Equal(t, image.Pt(wantConfig.Width, wantConfig.Height), image.Pt(actualConfig.Width, actualConfig.Height))
				require.Contains(t, string(data), "图1 · Image 1；图2 · Image 2")
			}
		}
		require.Equal(t, 1, count)
		require.Equal(t, &original, task)
	}
}

func TestExcelImageAttachmentsTextAndInputFile(t *testing.T) {
	for _, withImage := range []bool{false, true} {
		input := `{"type":"input_file","filename":"notes.txt","file_data":"data:text/plain;base64,` + base64.StdEncoding.EncodeToString([]byte("参考文字 UNIQUE")) + `"}`
		if withImage {
			input += `,{"type":"input_file","filename":"ref.png","file_data":"data:image/png;base64,` + excelImageTestPNGBase64 + `"}`
		}
		task, err := ParseOpenAIResponsesImageTask([]byte(`{"model":"gpt-image-2","input":[{"role":"user","content":[{"type":"input_text","text":"draw"},` + input + `]}]}`))
		require.NoError(t, err)
		before := cloneOpenAIImageTask(task)
		require.True(t, excelImageAdmissionCompatible(WithExcelImageAdmissionTask(context.Background(), task), excelImageAccountFixture()))
		_, err = PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: excelImageAccountFixture()})
		require.NoError(t, err)
		routeTask, err := prepareOpenAIImageRouteTextTask(task, OpenAIImageProtocolExcel)
		require.NoError(t, err)
		prepared, err := prepareExcelImageTask(routeTask)
		require.NoError(t, err)
		twice, err := prepareExcelImageTask(prepared)
		require.NoError(t, err)
		require.Equal(t, prepared.Prompt, twice.Prompt)
		require.Equal(t, 1, strings.Count(twice.Prompt, "UNIQUE"))
		body, ct, err := buildExcelImageBody(twice, "gpt-image-2", config.DefaultExcelConfig())
		require.NoError(t, err)
		if !withImage {
			require.Equal(t, openAIImagesGenerationsEndpoint, twice.Endpoint)
			require.Equal(t, twice.Prompt, gjson.GetBytes(body, "prompt").String())
		} else {
			require.Contains(t, ct, "multipart/form-data")
			require.Contains(t, string(body), "UNIQUE")
		}
		require.Equal(t, before, task)
	}
}

func TestExcelImageCollagePreservesDimensionsWithinByteBudget(t *testing.T) {
	// Exceeds the former 2048 input and 4096 canvas sides without a large buffer.
	uploads := []OpenAIImagesUpload{excelCollageTestUpload(t, 5000, 2, color.Black), excelCollageTestUpload(t, 5000, 2, color.White)}
	result, err := composeExcelImageUploads(uploads, excelUploadMaxBytes)
	require.NoError(t, err)
	require.Greater(t, len(result.Data), 1)
	require.Equal(t, "references.webp", result.FileName)
	require.Equal(t, "image/webp", result.ContentType)
	c, format, err := image.DecodeConfig(bytes.NewReader(result.Data))
	require.NoError(t, err)
	require.Equal(t, "webp", format)
	require.Equal(t, image.Pt(5000, 4), image.Pt(c.Width, c.Height))
	again, err := composeExcelImageUploads(uploads, 2048)
	require.NoError(t, err)
	againConfig, _, err := image.DecodeConfig(bytes.NewReader(again.Data))
	require.NoError(t, err)
	require.Equal(t, c, againConfig)
	// These are the exact options passed to the real encoder; no size target
	// overrides quality, and the output uses the lossy VP8 bitstream.
	require.Equal(t, &webp.EncoderOptions{Quality: 90}, excelCollageWebPOptions())
	require.Equal(t, "VP8 ", string(result.Data[12:16]))
	for _, data := range [][]byte{[]byte("binary\x00"), nil} {
		uploads[0].Data = data
		_, err = composeExcelImageUploads(uploads, 2048)
		require.Error(t, err)
	}
}

func TestExcelImageCollageFormatAndArithmeticBoundaries(t *testing.T) {
	maxInt := int(^uint(0) >> 1)
	for _, sizes := range [][]image.Point{
		{{0, 1}, {1, 1}}, {{-1, 1}, {1, 1}},
		{{maxInt, 2}, {1, 1}},
		{{maxInt / 8, 1}, {maxInt / 8, 1}, {maxInt / 8, 1}, {maxInt / 8, 1}, {maxInt / 8, 1}, {maxInt / 8, 1}, {maxInt / 8, 1}, {maxInt / 8, 1}, {maxInt / 8, 1}},
	} {
		rects, bounds := layoutExcelImageCollage(sizes)
		require.Empty(t, rects)
		require.Equal(t, image.Point{}, bounds)
	}
	// Layout remains original-size beyond former single and aggregate pixel limits.
	sizes := []image.Point{{4097, 4096}, {4097, 4096}, {4097, 4096}, {4097, 4096}}
	rects, bounds := layoutExcelImageCollage(sizes)
	require.Greater(t, bounds.X*bounds.Y, 64*1024*1024)
	for i, rect := range rects {
		require.Equal(t, sizes[i], rect.Size())
	}
}

func TestExcelUploadDimensionPlanning(t *testing.T) {
	for _, size := range []image.Point{{40, 20}, {15000, 11930}, {23168, 1}, {1, 23168}} {
		got, err := planExcelUploadDimensions(size)
		require.NoError(t, err)
		require.Equal(t, size, got, "exact boundaries do not resize")
	}
	for _, size := range []image.Point{{15000, 11931}, {23169, 1}, {50000, 25000}, {25000, 50000}} {
		got, err := planExcelUploadDimensions(size)
		require.NoError(t, err)
		require.NotEqual(t, size, got)
		require.LessOrEqual(t, got.X, excelUploadMaxDimension)
		require.LessOrEqual(t, got.Y, excelUploadMaxDimension)
		require.LessOrEqual(t, int64(got.X)*int64(got.Y), excelUploadMaxPixels)
		if got.X > 1 && got.Y > 1 {
			require.InDelta(t, float64(size.X)/float64(size.Y), float64(got.X)/float64(got.Y), 0.001)
		}
	}
	maxInt := int(^uint(0) >> 1)
	original := image.Pt(maxInt/4, 1)
	got := scaleExcelCollageRectangle(image.Rectangle{Max: original}, original, image.Pt(23168, 1))
	require.Equal(t, image.Rect(0, 0, 23168, 1), got)
	for _, size := range []image.Point{{0, 1}, {-1, 1}, {maxInt, maxInt}} {
		_, err := planExcelUploadDimensions(size)
		require.Error(t, err)
	}
}

func TestExcelUploadSourceDecodeBudget(t *testing.T) {
	require.NoError(t, validateExcelSourceDecodeDimensions(16384, 16384))
	require.NoError(t, validateExcelSourceDecodeDimensions(15000, 12000))
	require.ErrorContains(t, validateExcelSourceDecodeDimensions(16384, 16385), "source decode limit")
	// A valid header advertises a huge image but contains no pixel allocation.
	var header bytes.Buffer
	header.WriteString("GIF89a")
	header.Write([]byte{0xff, 0xff, 0xff, 0xff, 0, 0, 0})
	_, err := validateExcelReferenceImageBytes(header.Bytes())
	require.ErrorContains(t, err, "source decode limit")
	_, err = composeExcelImageUploads([]OpenAIImagesUpload{{Data: header.Bytes()}}, excelUploadMaxBytes)
	require.ErrorContains(t, err, "source decode limit")
}

func TestExcelUploadEncodeByteBoundaries(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 80, 40))
	for _, length := range []int{int(excelUploadMaxBytes) - 1, int(excelUploadMaxBytes)} {
		calls := 0
		data, err := encodeExcelUploadWithinLimit(src, excelUploadMaxBytes, func(w io.Writer, got image.Image, opts *webp.EncoderOptions) error {
			calls++
			require.Same(t, src, got, "within budget must not resize")
			require.Equal(t, &webp.EncoderOptions{Quality: 90}, opts)
			_, err := w.Write(make([]byte, length))
			return err
		})
		require.NoError(t, err)
		require.Len(t, data, length)
		require.Equal(t, 1, calls)
	}
	calls := 0
	data, err := encodeExcelUploadWithinLimit(src, excelUploadMaxBytes, func(w io.Writer, got image.Image, opts *webp.EncoderOptions) error {
		calls++
		require.Equal(t, &webp.EncoderOptions{Quality: 90}, opts)
		length := int(excelUploadMaxBytes) + 1
		if calls == 2 {
			require.Less(t, got.Bounds().Dx(), src.Bounds().Dx())
			require.InDelta(t, 2.0, float64(got.Bounds().Dx())/float64(got.Bounds().Dy()), 0.05)
			length = 50
		}
		_, err := w.Write(make([]byte, length))
		return err
	})
	require.NoError(t, err)
	require.Len(t, data, 50)
	require.Equal(t, 2, calls)
	calls = 0
	_, err = encodeExcelUploadWithinLimit(src, 1, func(w io.Writer, got image.Image, opts *webp.EncoderOptions) error {
		calls++
		require.Equal(t, float32(90), opts.Quality)
		_, err := w.Write([]byte{1, 2})
		return err
	})
	require.ErrorContains(t, err, "cannot fit upload byte limit")
	require.LessOrEqual(t, calls, excelUploadEncodeAttempts)
}

func TestExcelUploadCodecBoundaries(t *testing.T) {
	for _, width := range []int{16383, 16384, 23168, 23169} {
		input := excelCollageTestUpload(t, width, 1, color.Transparent)
		result, err := composeExcelImageUploads([]OpenAIImagesUpload{input}, excelUploadMaxBytes)
		require.NoError(t, err)
		decoded, format, err := image.Decode(bytes.NewReader(result.Data))
		require.NoError(t, err)
		require.Equal(t, image.Pt(min(width, excelUploadMaxDimension), 1), decoded.Bounds().Size())
		if width <= webp.MaxDimension {
			require.Equal(t, "webp", format)
			require.Equal(t, "references.webp", result.FileName)
			require.Equal(t, "image/webp", result.ContentType)
		} else {
			require.Equal(t, "jpeg", format)
			require.Equal(t, "references.jpg", result.FileName)
			require.Equal(t, "image/jpeg", result.ContentType)
			r, g, b, a := decoded.At(0, 0).RGBA()
			require.EqualValues(t, 65535, r)
			require.EqualValues(t, 65535, g)
			require.EqualValues(t, 65535, b)
			require.EqualValues(t, 65535, a)
		}
	}
}

func TestExcelUploadCodecSelectionAfterByteResize(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 16384, 1))
	calls := 0
	data, err := encodeExcelUploadWithinLimit(src, 100, func(out io.Writer, img image.Image, opts *webp.EncoderOptions) error {
		calls++
		require.Equal(t, float32(90), opts.Quality)
		if calls == 1 {
			require.True(t, excelUploadUsesJPEG(img.Bounds().Size()))
			_, err := out.Write(make([]byte, 101))
			return err
		}
		require.False(t, excelUploadUsesJPEG(img.Bounds().Size()))
		_, err := out.Write(make([]byte, 100))
		return err
	})
	require.NoError(t, err)
	require.Len(t, data, 100)
	require.Equal(t, 2, calls)
}

func TestExcelUploadJPEGAttachment(t *testing.T) {
	input := excelCollageTestUpload(t, 16384, 1, color.Transparent)
	_, err := uploadExcelAttachment(context.Background(), "input.png", "image/png", input.Data, nil, func(req *http.Request) (*http.Response, error) {
		_, params, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
		require.NoError(t, err)
		part, err := multipart.NewReader(req.Body, params["boundary"]).NextPart()
		require.NoError(t, err)
		require.Equal(t, "input.jpg", part.FileName())
		require.Equal(t, "image/jpeg", part.Header.Get("Content-Type"))
		data, err := io.ReadAll(part)
		require.NoError(t, err)
		require.Equal(t, "image/jpeg", http.DetectContentType(data))
		return excelTestResponse(200, `{"openai_file_id":"file-jpeg"}`), nil
	})
	require.NoError(t, err)
}

func TestExcelUploadGIFLogicalScreen(t *testing.T) {
	frame := image.NewPaletted(image.Rect(2, 2, 6, 6), color.Palette{color.RGBA{R: 255, A: 255}})
	var encoded bytes.Buffer
	require.NoError(t, gif.EncodeAll(&encoded, &gif.GIF{Image: []*image.Paletted{frame}, Delay: []int{0}, Config: image.Config{Width: 8, Height: 8}}))
	result, err := composeExcelImageUploads([]OpenAIImagesUpload{{Data: encoded.Bytes()}}, excelUploadMaxBytes)
	require.NoError(t, err)
	decoded, _, err := image.Decode(bytes.NewReader(result.Data))
	require.NoError(t, err)
	require.Equal(t, image.Rect(0, 0, 8, 8), decoded.Bounds())
	_, _, _, alpha := decoded.At(0, 0).RGBA()
	require.Zero(t, alpha)
	r, _, b, alpha := decoded.At(3, 3).RGBA()
	require.EqualValues(t, 65535, alpha)
	require.Greater(t, r, b)
}

func TestExcelUploadWebPReencodingAndAlpha(t *testing.T) {
	input := excelCollageTestUpload(t, 20, 10, color.NRGBA{R: 255, A: 128})
	first, err := composeExcelImageUploads([]OpenAIImagesUpload{input}, excelUploadMaxBytes)
	require.NoError(t, err)
	second, err := composeExcelImageUploads([]OpenAIImagesUpload{first}, excelUploadMaxBytes)
	require.NoError(t, err)
	for _, result := range []OpenAIImagesUpload{first, second} {
		img, format, err := image.Decode(bytes.NewReader(result.Data))
		require.NoError(t, err)
		require.Equal(t, "webp", format)
		require.Equal(t, image.Pt(20, 10), img.Bounds().Size())
		_, _, _, alpha := img.At(10, 5).RGBA()
		require.InDelta(t, 128*257, alpha, 257)
	}
}

func TestExcelImageAttachmentSafety(t *testing.T) {
	for _, value := range []string{"https://example.invalid/a.png", "data:application/octet-stream;base64,AAEC"} {
		task := excelImageTaskFixture()
		task.Endpoint = openAIImagesEditsEndpoint
		task.referenceInputs = []openAIReferenceInput{{FieldName: "file", Value: value}}
		_, err := prepareExcelImageTask(task)
		require.Error(t, err)
	}
	task := excelImageTaskFixture()
	task.Endpoint = openAIImagesEditsEndpoint
	for i := 0; i < 33; i++ {
		task.referenceInputs = append(task.referenceInputs, openAIReferenceInput{FieldName: "image", Value: fmt.Sprintf("data:image/png;base64,%s", excelImageTestPNGBase64)})
	}
	_, err := prepareExcelImageTask(task)
	require.ErrorContains(t, err, "count")
}

func TestExcelImageMultipartAttachmentsForward(t *testing.T) {
	for _, imageCount := range []int{0, 2} {
		var incoming bytes.Buffer
		writer := multipart.NewWriter(&incoming)
		require.NoError(t, writer.WriteField("model", "gpt-image-2"))
		require.NoError(t, writer.WriteField("prompt", "draw"))
		part, err := writer.CreateFormFile("file", "notes.txt")
		require.NoError(t, err)
		_, err = part.Write([]byte("REFERENCE_UNIQUE"))
		require.NoError(t, err)
		for i := 0; i < imageCount; i++ {
			part, err = writer.CreateFormFile("file", fmt.Sprintf("image-%d.png", i))
			require.NoError(t, err)
			raw, err := base64.StdEncoding.DecodeString(excelImageTestPNGBase64)
			require.NoError(t, err)
			_, err = part.Write(raw)
			require.NoError(t, err)
		}
		require.NoError(t, writer.Close())
		transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
			body, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			require.Equal(t, 1, strings.Count(string(body), "REFERENCE_UNIQUE"))
			if imageCount == 0 {
				require.Equal(t, excelImagesEndpointPrefix+"generations", req.URL.Path)
			} else {
				require.Equal(t, excelImagesEndpointPrefix+"edits", req.URL.Path)
				require.Equal(t, 1, strings.Count(string(body), `name="image";`))
				require.NotContains(t, string(body), `name="image[]"`)
			}
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(excelImageResponseFixture(`{"input_tokens":1,"output_tokens":1}`)))}, nil
		}}
		svc := excelImageServiceFixture(transport)
		c, _ := excelTestContext("")
		c.Request.URL.Path = openAIImagesEditsEndpoint
		c.Request.Header.Set("Content-Type", writer.FormDataContentType())
		parsed, err := svc.ParseOpenAIImagesRequest(c, incoming.Bytes())
		require.NoError(t, err)
		task, err := OpenAIImagesRequestToTask(parsed, incoming.Bytes())
		require.NoError(t, err)
		account := excelImageAccountFixture()
		require.True(t, excelImageAdmissionCompatible(WithExcelImageAdmissionTask(c.Request.Context(), task), account))
		plan, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: account})
		require.NoError(t, err)
		_, err = svc.ForwardOpenAIImageByRoute(c.Request.Context(), c, account, task, plan, "")
		require.NoError(t, err)
		require.Equal(t, 1, transport.calls)
	}
}

func TestExcelImageIngressPreservesTextLimits(t *testing.T) {
	runExcelImageIngressTextParts(t, 32)
	task := excelImageTaskFixture()
	task.Uploads = []OpenAIImagesUpload{{FieldName: "file", FileName: "notes.txt", ContentType: "text/plain", Data: []byte{0xff}}}
	_, err := PlanOpenAIImageRoute(OpenAIImageRoutePlanInput{Task: task, Account: excelImageAccountFixture()})
	require.Error(t, err)
}

func runExcelImageIngressTextParts(t *testing.T, size int) {
	t.Helper()
	for _, field := range []string{"file", "prompt"} {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		require.NoError(t, writer.WriteField("model", "gpt-image-2"))
		if size <= openAIImageMaxTextPartSize {
			upload := excelCollageTestUpload(t, 1, 1, color.Black)
			imagePart, err := writer.CreateFormFile("image", upload.FileName)
			require.NoError(t, err)
			_, err = imagePart.Write(upload.Data)
			require.NoError(t, err)
			if field == "file" {
				require.NoError(t, writer.WriteField("prompt", "draw"))
			}
		}
		var part io.Writer
		var err error
		if field == "file" {
			part, err = writer.CreateFormFile(field, "notes.txt")
		} else {
			part, err = writer.CreateFormField(field)
		}
		require.NoError(t, err)
		_, err = io.CopyN(part, strings.NewReader(strings.Repeat("a", size)), int64(size))
		require.NoError(t, err)
		require.NoError(t, writer.Close())
		c, _ := excelTestContext("")
		c.Request.URL.Path = openAIImagesEditsEndpoint
		c.Request.Header.Set("Content-Type", writer.FormDataContentType())
		_, err = (&OpenAIGatewayService{}).ParseOpenAIImagesRequest(c, body.Bytes())
		if size > openAIImageMaxTextPartSize {
			require.ErrorContains(t, err, "20MB")
		} else {
			require.NoError(t, err)
		}
	}
}

func TestExcelImageMultipartReferenceImagePolicy(t *testing.T) {
	runExcelImageMultipartReferenceImagePolicy(t, 0)
}

func runExcelImageMultipartReferenceImagePolicy(t *testing.T, trailingBytes int) {
	t.Helper()
	upload := excelCollageTestUpload(t, 1, 1, color.Black)
	upload.Data = append(upload.Data, make([]byte, trailingBytes)...)
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	require.NoError(t, writer.WriteField("model", "gpt-image-2"))
	require.NoError(t, writer.WriteField("prompt", "draw"))
	part, err := writer.CreateFormFile("file", "large.png")
	require.NoError(t, err)
	_, err = part.Write(upload.Data)
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	strict := &OpenAIImagesRequest{Endpoint: openAIImagesEditsEndpoint}
	require.NoError(t, parseOpenAIImagesMultipartRequest(body.Bytes(), writer.FormDataContentType(), strict))
	task := excelImageTaskFixture()
	task.Endpoint, task.Multipart = openAIImagesEditsEndpoint, true
	task.Body, task.ContentType = body.Bytes(), writer.FormDataContentType()
	prepared, err := prepareExcelImageTask(task)
	require.NoError(t, err)
	require.Len(t, prepared.referenceInputs, 1)
	require.Equal(t, upload.Data, prepared.referenceInputs[0].Upload.Data)
}

func TestExcelImageSingleReferenceAboveFormerPixelBudget(t *testing.T) {
	// Grayscale keeps the test's live pixel buffer small while exceeding 16 MiPx.
	img := image.NewGray(image.Rect(0, 0, 4097, 4096))
	var encoded bytes.Buffer
	require.NoError(t, png.Encode(&encoded, img))
	task := excelImageTaskFixture()
	task.Endpoint = openAIImagesEditsEndpoint
	task.Uploads = []OpenAIImagesUpload{{FieldName: "image", FileName: "large.png", ContentType: "image/png", Data: encoded.Bytes()}}
	require.True(t, excelImageAdmissionCompatible(WithExcelImageAdmissionTask(context.Background(), task), excelImageAccountFixture()))
	cfg := config.DefaultExcelConfig()
	cfg.MaxImageBytes = 1
	// Large inputs exercise planning/admission without an expensive full encode.
	target, err := planExcelUploadDimensions(img.Bounds().Size())
	require.NoError(t, err)
	require.Equal(t, img.Bounds().Size(), target)
	require.EqualValues(t, 1, cfg.MaxImageBytes)
}

func TestExcelImageReferenceBytesIgnoreLocalImageBudget(t *testing.T) {
	runExcelImageReferenceBytesIgnoreLocalImageBudget(t, 0)
}

func runExcelImageReferenceBytesIgnoreLocalImageBudget(t *testing.T, trailingBytes int) {
	t.Helper()
	upload := excelCollageTestUpload(t, 2, 2, color.Black)
	// Trailing bytes exercise compressed-byte gates without a large pixel buffer.
	upload.Data = append(upload.Data, make([]byte, trailingBytes)...)
	task := excelImageTaskFixture()
	task.Endpoint = openAIImagesEditsEndpoint
	task.Uploads = []OpenAIImagesUpload{upload, upload, upload}
	require.True(t, excelImageAdmissionCompatible(WithExcelImageAdmissionTask(context.Background(), task), excelImageAccountFixture()))
	cfg := config.DefaultExcelConfig()
	cfg.MaxImageBytes = 1
	body, _, err := buildExcelImageBody(task, "gpt-image-2", cfg)
	require.NoError(t, err)
	require.Contains(t, string(body), "image/webp")
	task.Uploads = []OpenAIImagesUpload{upload}
	body, _, err = buildExcelImageBody(task, "gpt-image-2", cfg)
	require.NoError(t, err)
	require.Contains(t, string(body), "image/webp")
	require.LessOrEqual(t, len(body), int(excelUploadMaxBytes))

	// The generic bridge and Excel both accept input_file image references.
	file := upload
	file.FieldName = "file"
	task.Uploads = []OpenAIImagesUpload{file}
	_, err = prepareExcelImageTask(task)
	require.NoError(t, err)
	_, _, err = classifyOpenAIResponsesImagesReferences(task)
	require.NoError(t, err)
	task.Uploads = nil
	task.referenceInputs = []openAIReferenceInput{{FieldName: "file", FileName: "large.png", Value: "data:image/png;base64," + base64.StdEncoding.EncodeToString(upload.Data)}}
	_, err = prepareExcelImageTask(task)
	require.NoError(t, err)
	_, _, err = classifyOpenAIResponsesImagesReferences(task)
	require.NoError(t, err)
}
