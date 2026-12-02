package service

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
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
	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
)

func TestExcelReferenceLabelsHistoryDuplicatesAndFiles(t *testing.T) {
	for _, body := range []string{`{"input":"draw"}`, `{"input":[{"role":"user","content":"draw"}]}`} {
		refs, err := extractExcelResponsesReferences([]byte(body))
		require.NoError(t, err)
		require.Empty(t, refs)
	}
	refs, err := extractExcelResponsesReferences([]byte(fmt.Sprintf(`{"input":[{"type":"image_generation_call","result":%q},{"role":"user","content":"draw"}]}`, excelImageTestPNGBase64)))
	require.NoError(t, err)
	require.Len(t, refs, 1)
	require.True(t, refs[0].excelHistory)
	require.Equal(t, "data:image/png;base64,"+excelImageTestPNGBase64, refs[0].Value)
	url := "data:image/png;base64," + excelImageTestPNGBase64
	body := []byte(fmt.Sprintf(`{"model":"gpt-image-2","input":[{"type":"image_generation_call","result":%q},{"role":"user","content":[{"type":"input_text","text":"draw"},{"type":"input_image","image_url":%q},{"type":"input_file","filename":"note.txt","file_data":"data:text/plain;base64,bm90ZQ=="},{"type":"input_file","filename":"picture.png","file_data":%q},{"type":"input_image","image_url":%q}]}]}`, url, url, url, url))
	task, err := ParseOpenAIResponsesImageTask(body)
	require.NoError(t, err)
	prepared, err := prepareExcelImageTask(task)
	require.NoError(t, err)
	require.Len(t, prepared.referenceInputs, 4)
	require.Equal(t, []string{"历史参考 H1", "图1 · Image 1", "图2 · Image 2", "图3 · Image 3"}, excelReferenceLabels(prepared.referenceInputs))
	twice, err := prepareExcelImageTask(prepared)
	require.NoError(t, err)
	require.Equal(t, prepared.Prompt, twice.Prompt)
	require.Equal(t, prepared.referenceInputs, twice.referenceInputs)
	_, _, generic, err := extractOpenAIResponsesImageInput(body)
	require.NoError(t, err)
	require.Len(t, generic, 3)
	for i := 0; i < 2; i++ {
		data, _, err := buildExcelImageBody(prepared, "gpt-image-2", config.DefaultExcelConfig())
		require.NoError(t, err)
		require.Equal(t, 1, strings.Count(string(data), "上传图片是一张参考拼图"))
	}
	require.NotContains(t, task.Prompt, "上传图片是一张参考拼图")
}

func TestExcelReferenceLabelsJSONAndMultipartSlotOrder(t *testing.T) {
	a := excelCollageTestUpload(t, 4, 2, color.Black)
	b := excelCollageTestUpload(t, 2, 4, color.White)
	aURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(a.Data)
	bURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(b.Data)
	task := excelImageTaskFixture()
	task.Endpoint = openAIImagesEditsEndpoint
	task.Body = []byte(fmt.Sprintf(`{"prompt":"draw","images":[%q,%q],"image":%q}`, bURL, aURL, bURL))
	prepared, err := prepareExcelImageTask(task)
	require.NoError(t, err)
	require.Len(t, prepared.referenceInputs, 3)
	for i, want := range []string{bURL, aURL, bURL} {
		require.Equal(t, want, prepared.referenceInputs[i].Value)
	}
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	require.NoError(t, w.WriteField("image", bURL))
	part, err := w.CreateFormFile("image", "a.png")
	require.NoError(t, err)
	_, err = part.Write(a.Data)
	require.NoError(t, err)
	require.NoError(t, w.WriteField("image", bURL))
	require.NoError(t, w.Close())
	task.Body = body.Bytes()
	task.ContentType = w.FormDataContentType()
	task.Multipart = true
	prepared, err = prepareExcelImageTask(task)
	require.NoError(t, err)
	require.Len(t, prepared.referenceInputs, 3)
	require.Equal(t, bURL, prepared.referenceInputs[0].Value)
	require.Equal(t, a.Data, prepared.referenceInputs[1].Upload.Data)
	require.Equal(t, bURL, prepared.referenceInputs[2].Value)
	require.Equal(t, []string{"图1 · Image 1", "图2 · Image 2", "图3 · Image 3"}, excelReferenceLabels(prepared.referenceInputs))
}

func TestExcelLabeledCollagePixelsAndBudgetRedraw(t *testing.T) {
	uploads := []OpenAIImagesUpload{excelCollageTestUpload(t, 800, 100, color.RGBA{255, 0, 0, 255}), excelCollageTestUpload(t, 1, 250, color.RGBA{0, 0, 255, 255}), excelCollageTestUpload(t, 40, 40, color.Transparent)}
	labels := []string{"图1 · Image 1", "图2 · Image 2", "图3 · Image 3"}
	f, err := loadOpenAITextFont()
	require.NoError(t, err)
	face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: 24, DPI: 72, Hinting: font.HintingFull})
	require.NoError(t, err)
	defer face.Close()
	calls := 0
	var heights []int
	encode := func(out io.Writer, src image.Image, _ *webp.EncoderOptions) error {
		calls++
		// The first tile is anchored at (0,0); its top border and content remain distinct.
		require.Equal(t, color.RGBA{48, 54, 64, 255}, color.RGBAModel.Convert(src.At(0, 0)))
		require.Equal(t, color.RGBA{255, 0, 0, 255}, color.RGBAModel.Convert(src.At(20, 3)))
		contentEnd := 3
		for ; contentEnd < src.Bounds().Dy(); contentEnd++ {
			if color.RGBAModel.Convert(src.At(20, contentEnd)) != (color.RGBA{255, 0, 0, 255}) {
				break
			}
		}
		// Count label ink rows below the separator, independent of image scaling.
		inkRows := 0
		width := 0
		for width < src.Bounds().Dx() && color.RGBAModel.Convert(src.At(width, 0)) == (color.RGBA{48, 54, 64, 255}) {
			width++
		}
		for y := contentEnd + 3; y < contentEnd+face.Metrics().Height.Ceil()*2+14; y++ {
			ink := false
			for x := 12; x < width-12; x++ {
				r, g, b, _ := src.At(x, y).RGBA()
				if r < 30000 && g < 30000 && b < 30000 {
					ink = true
					break
				}
			}
			if ink {
				inkRows++
			}
		}
		heights = append(heights, inkRows)
		if calls == 1 {
			_, e := out.Write(make([]byte, 200000))
			return e
		}
		return png.Encode(out, src)
	}
	result, err := composeExcelLabeledUploads(uploads, labels, 100000, encode)
	require.NoError(t, err)
	require.Equal(t, 2, calls)
	require.LessOrEqual(t, len(result.Data), 100000)
	require.Greater(t, heights[0], 30)
	require.Equal(t, heights[0], heights[1])
	_, err = composeExcelLabeledUploads(uploads, labels, 1, func(w io.Writer, _ image.Image, _ *webp.EncoderOptions) error {
		_, e := w.Write([]byte("too big"))
		return e
	})
	require.ErrorContains(t, err, "readable 24 px labels")
}

func TestExcelLabeledCollagePreviewMatchesMultipart(t *testing.T) {
	task := excelImageTaskFixture()
	task.Endpoint = openAIImagesEditsEndpoint
	task.Uploads = []OpenAIImagesUpload{excelCollageTestUpload(t, 30, 20, color.Black), excelCollageTestUpload(t, 20, 30, color.White)}
	var preview OpenAIImagesUpload
	calls := 0
	data, ct, err := buildExcelImageBody(task, "gpt-image-2", config.DefaultExcelConfig(), func(u OpenAIImagesUpload) { calls++; preview = u })
	require.NoError(t, err)
	require.Equal(t, 1, calls)
	_, params, err := mime.ParseMediaType(ct)
	require.NoError(t, err)
	r := multipart.NewReader(bytes.NewReader(data), params["boundary"])
	for {
		p, e := r.NextPart()
		if e == io.EOF {
			break
		}
		require.NoError(t, e)
		raw, e := io.ReadAll(p)
		require.NoError(t, e)
		if p.FormName() == "image" {
			require.Equal(t, preview.Data, raw)
			require.Equal(t, preview.ContentType, p.Header.Get("Content-Type"))
		}
	}
	task.Uploads = task.Uploads[:1]
	_, _, err = buildExcelImageBody(task, "gpt-image-2", config.DefaultExcelConfig(), func(OpenAIImagesUpload) { calls++ })
	require.NoError(t, err)
	require.Equal(t, 1, calls)
	task.Uploads = append(task.Uploads, OpenAIImagesUpload{ContentType: "image/png", Data: []byte("bad")})
	_, _, err = buildExcelImageBody(task, "gpt-image-2", config.DefaultExcelConfig(), func(OpenAIImagesUpload) { calls++ })
	require.Error(t, err)
	require.Equal(t, 1, calls)
}

func TestExcelCollageAccountTestPreviewIsolation(t *testing.T) {
	for _, mode := range []string{"public", AccountTestModeImage, AccountTestModeImageResponses} {
		t.Run(mode, func(t *testing.T) {
			var sent []byte
			var sentMIME string
			transport := &excelTestHTTP{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				_, params, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
				require.NoError(t, err)
				r := multipart.NewReader(req.Body, params["boundary"])
				for {
					p, err := r.NextPart()
					if err == io.EOF {
						break
					}
					require.NoError(t, err)
					data, err := io.ReadAll(p)
					require.NoError(t, err)
					if p.FormName() == "image" {
						sent = data
						sentMIME = p.Header.Get("Content-Type")
					}
				}
				return accountTestImageModeResponse("application/json", excelImageResponseFixture(`{"input_tokens":1,"output_tokens":2}`)), nil
			}}
			gateway := excelImageServiceFixture(transport)
			c, recorder := excelTestContext("")
			if mode == "public" {
				task := excelImageTaskFixture()
				task.Endpoint = openAIImagesEditsEndpoint
				task.InputImageURLs = []string{"data:image/png;base64," + excelImageTestPNGBase64, "data:image/png;base64," + excelImageTestPNGBase64}
				_, err := gateway.forwardExcelImages(c.Request.Context(), c, excelImageAccountFixture(), task, "")
				require.NoError(t, err)
				require.NotContains(t, recorder.Body.String(), "reference_collage")
			} else {
				svc := &AccountTestService{accountRepo: gateway.accountRepo, openaiGatewayService: gateway}
				err := svc.testExcelAccountConnection(c, excelImageAccountFixture(), "gpt-image-2", "draw", mode, AccountTestOptions{ImageDataURLs: []string{"data:image/png;base64," + excelImageTestPNGBase64, "data:image/png;base64," + excelImageTestPNGBase64}})
				require.NoError(t, err)
				events := parseAccountTestImageModeEvents(t, recorder.Body.String())
				count := 0
				for _, event := range events {
					if event.Type == "reference_collage" {
						count++
						require.Equal(t, "data:"+sentMIME+";base64,"+base64.StdEncoding.EncodeToString(sent), event.ImageURL)
						require.Empty(t, event.Text)
					} else {
						require.NotContains(t, event.Text, base64.StdEncoding.EncodeToString(sent))
					}
				}
				require.Equal(t, 1, count)
			}
			require.NotEmpty(t, sent)
		})
	}
}

func TestExcelLabeledCollage32SlotsDeterministic(t *testing.T) {
	upload := excelCollageTestUpload(t, 1, 20, color.Transparent)
	uploads := make([]OpenAIImagesUpload, 32)
	inputs := make([]openAIReferenceInput, 32)
	for i := range uploads {
		uploads[i] = upload
		inputs[i] = openAIReferenceInput{Value: "data:image/png;base64," + base64.StdEncoding.EncodeToString(upload.Data)}
	}
	labels := excelReferenceLabels(inputs)
	encode := func(w io.Writer, img image.Image, _ *webp.EncoderOptions) error { return png.Encode(w, img) }
	a, err := composeExcelLabeledUploads(uploads, labels, excelUploadMaxBytes, encode)
	require.NoError(t, err)
	b, err := composeExcelLabeledUploads(uploads, labels, excelUploadMaxBytes, encode)
	require.NoError(t, err)
	require.Equal(t, a.Data, b.Data)
	require.Equal(t, "图32 · Image 32", labels[31])
}
