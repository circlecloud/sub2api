package service

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"io"
	"math"
	"net/http"
	"strings"

	"github.com/deepteams/webp"
	"github.com/tidwall/gjson"
	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

// Parse each content slot independently so generic Responses deduplication does
// not erase user-visible image numbers. History is explicitly separate.
func extractExcelResponsesReferences(body []byte) ([]openAIReferenceInput, error) {
	if _, _, _, err := extractOpenAIResponsesImageInput(body); err != nil {
		return nil, err
	}
	input := gjson.GetBytes(body, "input")
	if input.Type == gjson.String {
		return nil, nil
	}
	items := input.Array()
	last := -1
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Get("role").String() == "user" {
			last = i
			break
		}
	}
	var inputs []openAIReferenceInput
	appendSlot := func(item gjson.Result, history bool) error {
		var texts, images []string
		var refs []openAIReferenceInput
		if err := appendOpenAIResponsesImageInputObject(item, &texts, &images, &refs); err != nil {
			return err
		}
		for i := range refs {
			refs[i].excelHistory = history
			// Responses image_generation_call.result can be bare base64.
			if history && !strings.Contains(refs[i].Value, ":") {
				if data, err := base64.StdEncoding.DecodeString(refs[i].Value); err == nil && excelPictureExtension(http.DetectContentType(data)) != "" {
					refs[i].Value = "data:" + http.DetectContentType(data) + ";base64," + refs[i].Value
				}
			}
		}
		inputs = append(inputs, refs...)
		return nil
	}
	if last > 0 {
		for i := last - 1; i >= max(0, last-3); i-- {
			if items[i].Get("type").String() == "image_generation_call" {
				if err := appendSlot(items[i], true); err != nil {
					return nil, err
				}
				break
			}
		}
	}
	selected := items
	if last >= 0 {
		selected = items[last : last+1]
	}
	for _, item := range selected {
		if content := item.Get("content"); content.Exists() {
			if content.Type == gjson.String {
				continue
			}
			for _, slot := range content.Array() {
				if err := appendSlot(slot, false); err != nil {
					return nil, err
				}
			}
		} else if err := appendSlot(item, item.Get("type").String() == "image_generation_call"); err != nil {
			return nil, err
		}
	}
	return inputs, nil
}

func excelReferenceLabels(inputs []openAIReferenceInput) []string {
	labels := make([]string, len(inputs))
	current, history := 0, 0
	for i, input := range inputs {
		if input.excelHistory {
			history++
			labels[i] = fmt.Sprintf("历史参考 H%d", history)
		} else {
			current++
			labels[i] = fmt.Sprintf("图%d · Image %d", current, current)
		}
	}
	return labels
}

func excelReferencePrompt(prompt string, labels []string) string {
	return prompt + "\n\n上传图片是一张参考拼图。区域标签（按输入顺序）：" + strings.Join(labels, "；") + "。每个带边框的区域下方标有图号和原始尺寸。图一／第一张／图1／Image 1均对应图1，其他序号同理。历史参考 H编号属于上一轮生成结果，不占本轮图号。边框、编号和尺寸文字仅用于定位参考区域，除非用户明确要求，不要绘制到最终成品中。"
}

const excelLabelFontSize = 24
const excelLabelBorder = 2
const excelLabelGap = 12

// Rebuild the canvas on every budget retry: only image content shrinks, never
// rasterized labels. Each render owns its face; the parsed CJK font is shared.
func composeExcelLabeledUploads(uploads []OpenAIImagesUpload, labels []string, maxBytes int64, encode func(io.Writer, image.Image, *webp.EncoderOptions) error) (result OpenAIImagesUpload, err error) {
	defer func() {
		if r := recover(); r != nil {
			result = OpenAIImagesUpload{}
			err = fmt.Errorf("Excel reference collage allocation or codec failed: %v", r)
		}
	}()
	if len(uploads) < 2 || len(uploads) > 32 || len(labels) != len(uploads) {
		return result, fmt.Errorf("Excel labeled collage requires 2 to 32 labeled images")
	}
	if maxBytes <= 0 || maxBytes > excelUploadMaxBytes {
		maxBytes = excelUploadMaxBytes
	}
	f, err := loadOpenAITextFont()
	if err != nil {
		return result, err
	}
	face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: excelLabelFontSize, DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		return result, err
	}
	defer face.Close()
	sizes := make([]image.Point, len(uploads))
	captions := make([]string, len(uploads))
	widths := make([]int, len(uploads))
	lineHeight := face.Metrics().Height.Ceil()
	footer := lineHeight*2 + 16
	for i, u := range uploads {
		c, _, e := image.DecodeConfig(bytes.NewReader(u.Data))
		if e != nil {
			return result, fmt.Errorf("Excel reference image %d has invalid header", i+1)
		}
		if e = validateExcelSourceDecodeDimensions(c.Width, c.Height); e != nil {
			return result, e
		}
		sizes[i] = image.Pt(c.Width, c.Height)
		captions[i] = fmt.Sprintf("原始尺寸：%d × %d px", c.Width, c.Height)
		widths[i] = max(font.MeasureString(face, labels[i]).Ceil(), font.MeasureString(face, captions[i]).Ceil()) + 24
	}
	scale := 1.0
	for attempt := 0; attempt < excelUploadEncodeAttempts; attempt++ {
		outer := make([]image.Point, len(sizes))
		content := make([]image.Point, len(sizes))
		for i, s := range sizes {
			content[i] = image.Pt(max(1, int(float64(s.X)*scale)), max(1, int(float64(s.Y)*scale)))
			outer[i] = image.Pt(max(content[i].X, widths[i])+2*excelLabelBorder+excelLabelGap, content[i].Y+footer+2*excelLabelBorder+excelLabelGap)
		}
		rects, bounds := layoutExcelImageCollage(outer)
		target, e := planExcelUploadDimensions(bounds)
		if e != nil {
			return result, e
		}
		if target != bounds {
			scale *= math.Min(float64(target.X)/float64(bounds.X), float64(target.Y)/float64(bounds.Y)) * 0.95
			continue
		}
		canvas := image.NewRGBA(image.Rectangle{Max: bounds})
		draw.Draw(canvas, canvas.Bounds(), image.NewUniform(color.RGBA{238, 240, 243, 255}), image.Point{}, draw.Src)
		for i, r := range rects {
			tile := image.Rect(r.Min.X, r.Min.Y, r.Max.X-excelLabelGap, r.Max.Y-excelLabelGap)
			draw.Draw(canvas, tile, image.NewUniform(color.RGBA{48, 54, 64, 255}), image.Point{}, draw.Src)
			inner := tile.Inset(excelLabelBorder)
			draw.Draw(canvas, inner, image.White, image.Point{}, draw.Src)
			x := inner.Min.X + (inner.Dx()-content[i].X)/2
			area := image.Rectangle{Min: image.Pt(x, inner.Min.Y), Max: image.Pt(x+content[i].X, inner.Min.Y+content[i].Y)}
			if e := drawExcelCollageImage(canvas, area, sizes[i], uploads[i].Data); e != nil {
				return result, e
			}
			y := inner.Min.Y + content[i].Y
			draw.Draw(canvas, image.Rect(inner.Min.X, y, inner.Max.X, y+excelLabelBorder), image.NewUniform(color.RGBA{48, 54, 64, 255}), image.Point{}, draw.Src)
			d := font.Drawer{Dst: canvas, Src: image.NewUniform(color.RGBA{30, 35, 43, 255}), Face: face}
			for j, text := range []string{labels[i], captions[i]} {
				d.Dot = fixed.P(inner.Min.X+(inner.Dx()-font.MeasureString(face, text).Ceil())/2, y+8+face.Metrics().Ascent.Ceil()+j*lineHeight)
				d.DrawString(text)
			}
		}
		var out bytes.Buffer
		if e := encode(&out, canvas, excelCollageWebPOptions()); e != nil {
			return result, e
		}
		if int64(out.Len()) <= maxBytes {
			data := out.Bytes()
			mime := http.DetectContentType(data)
			return OpenAIImagesUpload{FieldName: "image", FileName: "references." + excelPictureExtension(mime), ContentType: mime, Data: data}, nil
		}
		scale *= math.Min(0.9, math.Sqrt(float64(maxBytes)/float64(out.Len()))*0.95)
	}
	return result, fmt.Errorf("Excel reference collage cannot fit upload limits with readable %d px labels", excelLabelFontSize)
}
