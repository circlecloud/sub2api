package service

import (
	"bytes"
	"compress/lzw"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"strings"
	"sync"
	"testing"
	"time"
)

const openAIImageSpecialFormatsSVGFixture = `<svg xmlns="http://www.w3.org/2000/svg" width="64" height="48" viewBox="0 0 64 48"><rect width="64" height="48" fill="#168"/></svg>`

func openAIImageSpecialFormatsSVG(body string) string {
	return `<svg xmlns="http://www.w3.org/2000/svg" width="64" height="48">` + body + `</svg>`
}

func TestOpenAIImageSpecialFormatsSVGValidDocuments(t *testing.T) {
	cases := map[string]string{
		"minimal":                 openAIImageSpecialFormatsSVGFixture,
		"circle":                  openAIImageSpecialFormatsSVG(`<circle cx="10" cy="10" r="8"/>`),
		"prefixed namespace":      `<s:svg xmlns:s="http://www.w3.org/2000/svg" width="64" height="48"><s:rect width="64" height="48"/></s:svg>`,
		"XML declaration and BOM": "\xef\xbb\xbf<?xml version=\"1.0\" encoding=\"UTF-8\" standalone=\"yes\"?>\n" + openAIImageSpecialFormatsSVGFixture,
		"viewBox dimensions":      `<svg xmlns="http://www.w3.org/2000/svg" viewBox="-4 -8 64 48"><path d="M0 0 L20 20Z"/></svg>`,
		"scaled viewBox":          `<svg xmlns="http://www.w3.org/2000/svg" width="64px" height="48px" viewBox="0 0 16 12"><rect width="16" height="12"/></svg>`,
		"geometry and transforms": openAIImageSpecialFormatsSVG(`<g transform="translate(1,-2) scale(1.5) rotate(20 2 3) skewX(4) skewY(2) matrix(1 0 0 1 0 0)"><path d="M0 0 1 1L2 2h3v4C1 2 3 4 5 6s1 2 3 4Q1 2 3 4t1 2A3 4 30 0 1 12 14z" stroke="rgb(10,20,30)" stroke-width="1"/><ellipse cx="12" cy="13" rx="2" ry="3"/><line x1="1" y1="2" x2="3" y2="4"/><polyline points="0,0 1,1"/><polygon points="0 0 1 1 2 0"/></g>`),
		"text":                    openAIImageSpecialFormatsSVG(`<title>示意图</title><desc>Only local vectors &amp; text</desc><text x="1" y="20" font-family="Arial, sans-serif" font-size="12" font-weight="bold" text-anchor="start" dominant-baseline="middle">你好<tspan dx="1" dy="2" fill="rgba(2,3,4,0.5)">SVG &#38; text</tspan></text>`),
		"gradients clip and use":  openAIImageSpecialFormatsSVG(`<defs><linearGradient id="base" gradientUnits="objectBoundingBox" x1="0%" x2="100%"><stop offset="0" stop-color="#123"/><stop offset="100%" stop-color="hsl(180,50%,50%)" stop-opacity="50%"/></linearGradient><radialGradient id="paint" href="#base" cx="50%" cy="50%" r="50%" gradientTransform="translate(0 0)" spreadMethod="reflect"/><clipPath id="clip"><circle cx="12" cy="12" r="12"/></clipPath><symbol id="shape" viewBox="0 0 24 24"><rect width="24" height="24" fill="url(#paint)"/></symbol></defs><use href="#shape" width="24" height="24" clip-path="url(#clip)"/>`),
		"xlink use":               `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" width="64" height="48"><defs><g id="shape"><rect width="10" height="10"/></g></defs><use xlink:href="#shape"/></svg>`,
		"inert comments":          " \n" + openAIImageSpecialFormatsSVG(`<!-- <script>not markup</script> --><rect width="10" height="10"/>`) + "\n ",
	}
	for name, document := range cases {
		t.Run(name, func(t *testing.T) {
			data := []byte(document)
			info, err := validateOpenAIImageSVG(data, "64x48")
			if err != nil {
				t.Fatal(err)
			}
			if info.Width != 64 || info.Height != 48 || !bytes.Equal(info.Bytes, data) {
				t.Fatalf("unexpected metadata or rewritten document: %+v", info)
			}
		})
	}
}

func TestOpenAIImageSpecialFormatsSVGRejectsUnsafeDocuments(t *testing.T) {
	cases := map[string]string{
		"script":                          `<script>alert(1)</script>`,
		"event handler":                   `<rect width="1" height="1" onload="alert(1)"/>`,
		"mixed case event":                `<rect width="1" height="1" oNLoad="alert(1)"/>`,
		"foreign object":                  `<foreignObject><div>html</div></foreignObject>`,
		"embedded raster":                 `<image href="data:image/png;base64,eA=="/>`,
		"external image":                  `<image href="https://example.test/a.png"/>`,
		"external use":                    `<use href="https://example.test/a.svg#shape"/>`,
		"javascript use":                  `<use href="javascript:alert(1)"/>`,
		"data use":                        `<use href="data:image/svg+xml,%3Csvg%3E"/>`,
		"protocol relative use":           `<use href="//example.test/a.svg"/>`,
		"external paint":                  `<rect width="1" height="1" fill="url(https://example.test/p)"/>`,
		"paint fallback":                  `<rect width="1" height="1" fill="url(#p) red"/>`,
		"CSS escaped paint":               `<rect width="1" height="1" fill="u\72l(#p)"/>`,
		"style element":                   `<style>rect{fill:red}</style><rect width="1" height="1"/>`,
		"style attribute":                 `<rect width="1" height="1" style="fill:red"/>`,
		"CSS expression":                  `<rect width="1" height="1" fill="expression(alert(1))"/>`,
		"external font":                   `<text font-family="url(https://example.test/font)">text</text>`,
		"animation":                       `<animate attributeName="href" values="javascript:alert(1)"/>`,
		"unknown element":                 `<filter><feImage href="https://example.test/a"/></filter>`,
		"unknown attribute":               `<rect width="1" height="1" display="none"/>`,
		"xml base":                        `<rect xml:base="https://example.test" width="1" height="1"/>`,
		"namespaced event":                `<rect xmlns:e="http://www.w3.org/1999/xlink" e:onload="alert(1)" width="1" height="1"/>`,
		"unknown namespace":               `<rect xmlns:e="https://example.test/ns" width="1" height="1"/>`,
		"undeclared prefix":               `<evil:rect width="1" height="1"/>`,
		"namespace reset":                 `<rect xmlns="" width="1" height="1"/>`,
		"foreign namespace":               `<rect xmlns="http://www.w3.org/1999/xhtml" width="1" height="1"/>`,
		"nested svg":                      `<svg width="1" height="1"><rect width="1" height="1"/></svg>`,
		"duplicate attributes":            `<rect width="1" width="2" height="1"/>`,
		"duplicate href aliases":          `<defs><rect id="r" width="1" height="1"/></defs><use xmlns:xlink="http://www.w3.org/1999/xlink" href="#r" xlink:href="#r"/>`,
		"duplicate ids":                   `<rect id="a" width="1" height="1"/><circle id="a" r="1"/>`,
		"malformed id":                    `<rect id="a b" width="1" height="1"/>`,
		"missing reference":               `<use href="#missing"/>`,
		"empty reference":                 `<use href="#"/>`,
		"missing use href":                `<use/>`,
		"incompatible reference":          `<defs><rect id="p" width="1" height="1"/></defs><rect width="1" height="1" fill="url(#p)"/>`,
		"gradient used as geometry":       `<defs><linearGradient id="p"><stop offset="0"/></linearGradient></defs><use href="#p"/>`,
		"self reference":                  `<use id="a" href="#a"/>`,
		"ancestor cycle":                  `<g id="a"><use href="#a"/></g>`,
		"indirect cycle":                  `<defs><g id="a"><use href="#b"/></g><g id="b"><use href="#a"/></g></defs><use href="#a"/>`,
		"gradient cycle":                  `<defs><linearGradient id="a" href="#b"/><radialGradient id="b" href="#a"/></defs><rect width="1" height="1" fill="url(#a)"/>`,
		"clip cycle":                      `<defs><clipPath id="a"><g clip-path="url(#a)"><rect width="1" height="1"/></g></clipPath></defs><rect width="1" height="1"/>`,
		"definitions only":                `<defs><rect width="1" height="1"/></defs>`,
		"symbol only":                     `<symbol id="s"><circle r="1"/></symbol>`,
		"description only":                `<title>hello</title><desc>vector</desc>`,
		"empty path":                      `<path d=""/>`,
		"text outside text element":       `<g>arbitrary prose<rect width="1" height="1"/></g>`,
		"invalid nesting":                 `<text><rect width="1" height="1"/></text>`,
		"misplaced stop":                  `<stop offset="0"/><rect width="1" height="1"/>`,
		"invalid numeric":                 `<circle r="NaN"/>`,
		"huge number":                     `<circle r="1e100"/>`,
		"numeric suffix":                  `<circle r="12junk"/>`,
		"negative radius":                 `<circle r="-1"/>`,
		"unicode numeric whitespace":      `<circle r="&#160;1"/>`,
		"invalid opacity":                 `<rect width="1" height="1" opacity="1.01"/>`,
		"invalid opacity unit":            `<rect width="1" height="1" opacity="1px"/>`,
		"invalid list":                    `<polyline points="0,,0 1 1"/>`,
		"odd point list":                  `<polyline points="0 0 1"/>`,
		"trailing numeric comma":          `<polyline points="0 0 1 1,"/>`,
		"negative dash":                   `<rect width="1" height="1" stroke-dasharray="1 -1"/>`,
		"zero dash":                       `<rect width="1" height="1" stroke-dasharray="0 0"/>`,
		"unsupported transform":           `<rect width="1" height="1" transform="url(#x)"/>`,
		"invalid transform arity":         `<rect width="1" height="1" transform="matrix(1 2)"/>`,
		"invalid transform trailing text": `<rect width="1" height="1" transform="translate(1) garbage"/>`,
		"path invalid command":            `<path d="M0 0 R1 1"/>`,
		"path invalid operand count":      `<path d="M0 0 L1"/>`,
		"path no moveto":                  `<path d="L1 1"/>`,
		"path invalid arc flag":           `<path d="M0 0 A1 1 0 2 0 2 2"/>`,
		"path negative arc radius":        `<path d="M0 0 A-1 1 0 0 0 2 2"/>`,
		"path malformed comma":            `<path d="M0 0,L1 1"/>`,
		"path empty command":              `<path d="M0 0 L Z"/>`,
		"path entity external":            `<path d="&external;"/>`,
		"processing instruction":          `<?xml-stylesheet href="https://example.test/style"?><rect width="1" height="1"/>`,
		"XML declaration inside":          `<?xml version="1.0"?><rect width="1" height="1"/>`,
		"doctype inside":                  `<!DOCTYPE svg><rect width="1" height="1"/>`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := validateOpenAIImageSVG([]byte(openAIImageSpecialFormatsSVG(body)), ""); err == nil {
				t.Fatal("unsafe or invalid SVG accepted")
			}
		})
	}
	wholeDocuments := map[string]string{
		"namespace free":             `<svg width="64" height="48"><rect width="1" height="1"/></svg>`,
		"CDATA before root":          `<![CDATA[ ]]>` + openAIImageSpecialFormatsSVGFixture,
		"entity after root":          openAIImageSpecialFormatsSVGFixture + `&#32;`,
		"unicode space outside root": "\u00a0" + openAIImageSpecialFormatsSVGFixture,
		"HTML":                       `<html><svg><rect width="1" height="1"/></svg></html>`,
		"wrong root namespace":       `<svg xmlns="http://www.w3.org/1999/xhtml" width="64" height="48"><rect width="1" height="1"/></svg>`,
		"mixed default namespace":    `<svg width="64" height="48"><rect xmlns="http://www.w3.org/2000/svg" width="1" height="1"/></svg>`,
		"multiple documents":         openAIImageSpecialFormatsSVGFixture + openAIImageSpecialFormatsSVGFixture,
		"description prefix":         "Here is the image:\n" + openAIImageSpecialFormatsSVGFixture,
		"description suffix":         openAIImageSpecialFormatsSVGFixture + "\nEnd of image.",
		"doctype":                    `<!DOCTYPE svg>` + openAIImageSpecialFormatsSVGFixture,
		"entity declaration":         `<!DOCTYPE svg [<!ENTITY external SYSTEM "file:///etc/passwd">]>` + openAIImageSpecialFormatsSVGFixture,
		"entity expansion":           `<!DOCTYPE svg [<!ENTITY x "xxxxxxxx">]>` + openAIImageSpecialFormatsSVG(`<text>&x;</text>`),
		"unexpected PI":              `<?unsafe?>` + openAIImageSpecialFormatsSVGFixture,
		"multiple XML declarations":  `<?xml version="1.0"?><?xml version="1.0"?>` + openAIImageSpecialFormatsSVGFixture,
		"unexpected encoding":        `<?xml version="1.0" encoding="ISO-8859-1"?>` + openAIImageSpecialFormatsSVGFixture,
		"malformed XML declaration":  `<?xml version="1.0" unknown="x"?>` + openAIImageSpecialFormatsSVGFixture,
		"invalid UTF8":               "\xff" + openAIImageSpecialFormatsSVGFixture,
		"truncated":                  strings.TrimSuffix(openAIImageSpecialFormatsSVGFixture, `</svg>`),
	}
	for name, document := range wholeDocuments {
		t.Run(name, func(t *testing.T) {
			if _, err := validateOpenAIImageSVG([]byte(document), ""); err == nil {
				t.Fatal("unsafe or invalid document accepted")
			}
		})
	}
}

func TestOpenAIImageSpecialFormatsSVGDimensions(t *testing.T) {
	for _, size := range []string{"", "auto", "64x48"} {
		if _, err := validateOpenAIImageSVG([]byte(openAIImageSpecialFormatsSVGFixture), size); err != nil {
			t.Fatal(err)
		}
	}
	for _, size := range []string{"48x64", "64x49", "64", "64X48", "auto ", "-64x48", "64.0x48", "0x48", "99999999999999999999x48"} {
		t.Run(size, func(t *testing.T) {
			if _, err := validateOpenAIImageSVG([]byte(openAIImageSpecialFormatsSVGFixture), size); err == nil {
				t.Fatal("invalid requested dimensions accepted")
			}
		})
	}
	for _, attrs := range []string{``, `width="64"`, `width="0" height="48"`, `width="-1" height="48"`, `width="4097" height="48"`, `width="100%" height="48"`, `viewBox="0 0 64 0"`, `viewBox="0 0 -64 48"`, `viewBox="0 0 64 48 2"`, `viewBox="0 0 NaN 48"`, `width="64" height="48" viewBox="0 0 0 48"`} {
		t.Run(attrs, func(t *testing.T) {
			document := `<svg xmlns="http://www.w3.org/2000/svg" ` + attrs + `><rect width="1" height="1"/></svg>`
			if _, err := validateOpenAIImageSVG([]byte(document), ""); err == nil {
				t.Fatal("invalid root dimensions accepted")
			}
		})
	}
	fractional := []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="1.5" height="2.1"><rect width="1" height="1"/></svg>`)
	info, err := validateOpenAIImageSVG(fractional, "auto")
	if err != nil || info.Width != 2 || info.Height != 3 {
		t.Fatalf("fractional dimensions: %+v %v", info, err)
	}
	if _, err := validateOpenAIImageSVG(fractional, "2x3"); err == nil {
		t.Fatal("rounded dimensions must not satisfy an explicit size")
	}
}

func TestOpenAIImageSpecialFormatsSVGBudgets(t *testing.T) {
	validDepth := openAIImageSpecialFormatsSVG(strings.Repeat(`<g>`, 30) + `<rect width="1" height="1"/>` + strings.Repeat(`</g>`, 30))
	if _, err := validateOpenAIImageSVG([]byte(validDepth), ""); err != nil {
		t.Fatal(err)
	}
	validNodes := openAIImageSpecialFormatsSVG(strings.Repeat(`<rect width="1" height="1"/>`, openAIImageSVGMaxNodes-1))
	if _, err := validateOpenAIImageSVG([]byte(validNodes), ""); err != nil {
		t.Fatal(err)
	}
	padded := openAIImageSpecialFormatsSVG(`<rect width="1" height="1"/><!--` + strings.Repeat("x", openAIImageSVGMaxBytes-len(openAIImageSpecialFormatsSVG(`<rect width="1" height="1"/><!---->`))) + `-->`)
	if len(padded) != openAIImageSVGMaxBytes {
		t.Fatalf("fixture has %d bytes", len(padded))
	}
	if _, err := validateOpenAIImageSVG([]byte(padded), ""); err != nil {
		t.Fatal(err)
	}
	var expansion strings.Builder
	expansion.WriteString(`<defs><g id="g0"><rect width="1" height="1"/></g>`)
	for i := 1; i < 16; i++ {
		fmt.Fprintf(&expansion, `<g id="g%d"><use href="#g%d"/><use href="#g%d"/></g>`, i, i-1, i-1)
	}
	expansion.WriteString(`</defs><use href="#g15"/>`)
	var references strings.Builder
	references.WriteString(`<defs><g id="r0"><rect width="1" height="1"/></g>`)
	for i := 1; i < 25; i++ {
		fmt.Fprintf(&references, `<g id="r%d"><use href="#r%d"/></g>`, i, i-1)
	}
	references.WriteString(`</defs><use href="#r24"/>`)
	cases := map[string]string{
		"reference depth":     openAIImageSpecialFormatsSVG(references.String()),
		"bytes":               padded + " ",
		"nodes":               openAIImageSpecialFormatsSVG(strings.Repeat(`<rect width="1" height="1"/>`, openAIImageSVGMaxNodes)),
		"depth":               openAIImageSpecialFormatsSVG(strings.Repeat(`<g>`, 31) + `<rect width="1" height="1"/>` + strings.Repeat(`</g>`, 31)),
		"path bytes":          openAIImageSpecialFormatsSVG(`<path d="M0 0L1 1` + strings.Repeat(" ", openAIImageSVGMaxPathBytes) + `"/>`),
		"path commands":       openAIImageSpecialFormatsSVG(`<path d="M0 0L1 1` + strings.Repeat("Z", openAIImageSVGMaxExpansion) + `"/>`),
		"numeric operations":  openAIImageSpecialFormatsSVG(`<path d="M0 0L` + strings.Repeat("0 0 ", openAIImageSVGMaxNumbers/2) + `"/>`),
		"text bytes":          openAIImageSpecialFormatsSVG(`<text>` + strings.Repeat("x", (128<<10)+1) + `</text>`),
		"transform chain":     openAIImageSpecialFormatsSVG(`<rect width="1" height="1" transform="` + strings.Repeat(`translate(1) `, 33) + `"/>`),
		"reference expansion": openAIImageSpecialFormatsSVG(expansion.String()),
	}
	for name, document := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := validateOpenAIImageSVG([]byte(document), ""); err == nil {
				t.Fatal("budget exceeded without an error")
			}
		})
	}
}

func TestOpenAIImageSpecialFormatsSVGDocumentExtraction(t *testing.T) {
	for _, text := range []string{openAIImageSpecialFormatsSVGFixture, " \n" + openAIImageSpecialFormatsSVGFixture + "\n", "```svg\n" + openAIImageSpecialFormatsSVGFixture + "\n```", "```XML\r\n" + openAIImageSpecialFormatsSVGFixture + "\r\n```", "```\n" + openAIImageSpecialFormatsSVGFixture + "\n```"} {
		document, err := extractOpenAIImageSVGDocument(text)
		if err != nil || string(document) != openAIImageSpecialFormatsSVGFixture {
			t.Fatalf("valid extraction failed: %v", err)
		}
	}
	for _, inner := range []string{openAIImageSpecialFormatsSVGFixture, "\n " + openAIImageSpecialFormatsSVGFixture + "\t\n"} {
		document, err := extractOpenAIImageSVGDocument("<escape>" + inner + "</escape>")
		if err != nil || string(document) != inner {
			t.Fatalf("escape extraction failed or changed inner bytes: %v", err)
		}
	}
	for _, text := range []string{
		"", "Here is SVG:\n" + openAIImageSpecialFormatsSVGFixture, openAIImageSpecialFormatsSVGFixture + "Done", openAIImageSpecialFormatsSVGFixture + openAIImageSpecialFormatsSVGFixture,
		"```svg\n" + openAIImageSpecialFormatsSVGFixture, "```html\n" + openAIImageSpecialFormatsSVGFixture + "\n```", "```svg\n" + openAIImageSpecialFormatsSVGFixture + "\n```\nmore prose", "```svg\n" + openAIImageSpecialFormatsSVGFixture + "\n```\n```svg\n" + openAIImageSpecialFormatsSVGFixture + "\n```", strings.Repeat("x", openAIImageSVGMaxBytes+1),
		"<escape></escape>",
		"<escape>" + openAIImageSpecialFormatsSVGFixture,
		openAIImageSpecialFormatsSVGFixture + "</escape>",
		`<escape class="svg">` + openAIImageSpecialFormatsSVGFixture + "</escape>",
		"<escape><escape>" + openAIImageSpecialFormatsSVGFixture + "</escape></escape>",
		"<escape>" + openAIImageSpecialFormatsSVGFixture + "</escape><escape>" + openAIImageSpecialFormatsSVGFixture + "</escape>",
		"<escape>" + openAIImageSpecialFormatsSVGFixture + openAIImageSpecialFormatsSVGFixture + "</escape>",
		"Explanation\n<escape>" + openAIImageSpecialFormatsSVGFixture + "</escape>",
		"<escape>" + openAIImageSpecialFormatsSVGFixture + "</escape>\nExplanation",
		"<escape>Explanation\n" + openAIImageSpecialFormatsSVGFixture + "</escape>",
		"<escape>" + openAIImageSpecialFormatsSVGFixture + "\nExplanation</escape>",
		"<escape>&lt;svg xmlns=&quot;http://www.w3.org/2000/svg&quot;/&gt;</escape>",
		`<escape><svg width="64" height="48"><rect width="64" height="48"/></svg></escape>`,
		"<escape>" + openAIImageSpecialFormatsSVG(`<script>alert(1)</script>`) + "</escape>",
		"<escape>" + openAIImageSpecialFormatsSVG(`<image href="https://example.test/image.png"/>`) + "</escape>",
		"<escape>" + openAIImageSpecialFormatsSVG(`<style>rect{fill:red}</style><rect width="1" height="1"/>`) + "</escape>",
		"<escape>```svg\n" + openAIImageSpecialFormatsSVGFixture + "\n```</escape>",
		"```svg\n<escape>" + openAIImageSpecialFormatsSVGFixture + "</escape>\n```",
	} {
		if _, err := extractOpenAIImageSVGDocument(text); err == nil {
			t.Fatal("non-document or multiple blocks extracted")
		}
	}
}

func openAIImageSpecialFormatsGIF(t *testing.T, frameCount int) []byte {
	t.Helper()
	palette := color.Palette{color.Black, color.White, color.RGBA{R: 255, A: 255}, color.RGBA{B: 255, A: 255}}
	animation := &gif.GIF{LoopCount: 0, Config: image.Config{ColorModel: palette, Width: 8, Height: 6}}
	for i := 0; i < frameCount; i++ {
		frame := image.NewPaletted(image.Rect(0, 0, 8, 6), palette)
		for j := range frame.Pix {
			frame.Pix[j] = uint8((i + j) % len(palette))
		}
		animation.Image = append(animation.Image, frame)
		animation.Delay = append(animation.Delay, 5+i%20)
		animation.Disposal = append(animation.Disposal, gif.DisposalBackground)
	}
	var out bytes.Buffer
	if err := gif.EncodeAll(&out, animation); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestOpenAIImageSpecialFormatsGIFRealAnimation(t *testing.T) {
	for _, frames := range []int{2, 8, 120} {
		t.Run(fmt.Sprint(frames), func(t *testing.T) {
			data := openAIImageSpecialFormatsGIF(t, frames)
			info, err := validateOpenAIImageGIF(context.Background(), data)
			if err != nil {
				t.Fatal(err)
			}
			if info.Width != 8 || info.Height != 6 || info.FrameCount != frames || len(info.FrameDurationsMS) != frames || info.DecodedPixels != int64(48*frames) || !bytes.Equal(info.Bytes, data) {
				t.Fatalf("unexpected GIF metadata: %+v", info)
			}
			total := 0
			for i, duration := range info.FrameDurationsMS {
				if duration != (5+i%20)*10 {
					t.Fatalf("duration %d is %d", i, duration)
				}
				total += duration
			}
			if info.DurationMS != total {
				t.Fatal("incorrect total duration")
			}
		})
	}
}

func TestOpenAIImageSpecialFormatsGIFBackgroundIndexCompatibility(t *testing.T) {
	base := openAIImageSpecialFormatsGIF(t, 2)
	for _, background := range []byte{0, 3, 4, 255} {
		t.Run(fmt.Sprint(background), func(t *testing.T) {
			data := bytes.Clone(base)
			data[11] = background
			if data[10]&0x80 == 0 || data[10]&7 != 1 {
				t.Fatal("fixture must have a four-entry global palette")
			}
			decoded, err := gif.DecodeAll(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			info, err := validateOpenAIImageGIF(context.Background(), data)
			if err != nil || info.FrameCount != len(decoded.Image) || !bytes.Equal(info.Bytes, data) {
				t.Fatalf("background index compatibility: %+v %v", info, err)
			}
		})
	}

	data := bytes.Clone(base)
	data[11] = 255
	_, frames, err := openAIImageGIFScan(context.Background(), data)
	if err != nil {
		t.Fatal(err)
	}
	pixels := make([]byte, 8*6)
	pixels[0] = 4 // Actual pixel index outside the four-entry palette.
	var compressed bytes.Buffer
	writer := lzw.NewWriter(&compressed, lzw.LSB, 3)
	if _, err := writer.Write(pixels); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	bad := append(bytes.Clone(data[:frames[0].dataStart]), byte(compressed.Len()))
	bad[frames[0].dataStart-1] = 3
	bad = append(bad, compressed.Bytes()...)
	bad = append(bad, 0)
	bad = append(bad, data[frames[0].dataEnd:]...)
	if _, err := gif.DecodeAll(bytes.NewReader(bad)); err == nil {
		t.Fatal("standard decoder accepted an invalid pixel index")
	}
	if _, err := validateOpenAIImageGIF(context.Background(), bad); err == nil {
		t.Fatal("invalid pixel index accepted with a tolerated background index")
	}
}

func TestOpenAIImageSpecialFormatsGIFMinimalAnimation(t *testing.T) {
	// Two distinct 1x1 frames, manually assembled without a whole-image decoder.
	data := []byte("GIF89a\x01\x00\x01\x00\x80\x00\x00\x00\x00\x00\xff\xff\xff")
	for _, pixel := range []byte{0, 1} {
		data = append(data, 0x21, 0xf9, 4, 0, 1, 0, 0, 0)
		data = append(data, 0x2c, 0, 0, 0, 0, 1, 0, 1, 0, 0)
		data = append(data, 2, 2, 0x44|(pixel<<3), 0x01, 0)
	}
	data = append(data, 0x3b)
	info, err := validateOpenAIImageGIF(context.Background(), data)
	if err != nil || info.FrameCount != 2 || info.DurationMS != 20 || info.DecodedPixels != 2 {
		t.Fatalf("minimal animation: %+v %v", info, err)
	}
}

func TestOpenAIImageSpecialFormatsGIFOptionalGraphicControl(t *testing.T) {
	for name, delays := range map[string][]int{
		"explicit zero":               {0, 0},
		"all omitted":                 {-1, -1},
		"omitted then positive":       {-1, 5},
		"positive then omitted":       {5, -1},
		"mixed zero omitted positive": {0, -1, 5},
	} {
		t.Run(name, func(t *testing.T) {
			data := []byte("GIF89a\x01\x00\x01\x00\x80\x00\x00\x00\x00\x00\xff\xff\xff")
			for i, delay := range delays {
				if delay >= 0 {
					data = append(data, 0x21, 0xf9, 4, 0, byte(delay), 0, 0, 0)
				}
				data = append(data, 0x2c, 0, 0, 0, 0, 1, 0, 1, 0, 0)
				data = append(data, 2, 2, 0x44|(byte(i%2)<<3), 0x01, 0)
			}
			data = append(data, 0x3b)
			info, err := validateOpenAIImageGIF(context.Background(), data)
			if err != nil || info.FrameCount != len(delays) || !bytes.Equal(info.Bytes, data) {
				t.Fatalf("optional graphic control: %+v %v", info, err)
			}
			decoded, err := gif.DecodeAll(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			total := 0
			for i, delay := range delays {
				if delay < 0 {
					delay = 0
				}
				if info.FrameDurationsMS[i] != delay*10 || decoded.Delay[i] != delay {
					t.Fatalf("frame %d lost its actual duration: %+v", i, info)
				}
				total += delay * 10
			}
			if info.DurationMS != total {
				t.Fatal("incorrect total duration")
			}
		})
	}
	// A transparent index from a four-color frame must not leak into a
	// following frame with its own two-color table and no GCE.
	data := []byte("GIF89a\x01\x00\x01\x00\x81\x00\x00\x00\x00\x00\xff\xff\xff\xff\x00\x00\x00\x00\xff")
	data = append(data, 0x21, 0xf9, 4, 1, 5, 0, 3, 0)
	data = append(data, 0x2c, 0, 0, 0, 0, 1, 0, 1, 0, 0, 2, 2, 0x44, 0x01, 0)
	data = append(data, 0x2c, 0, 0, 0, 0, 1, 0, 1, 0, 0x80, 0, 0, 0, 255, 255, 255, 2, 2, 0x4c, 0x01, 0, 0x3b)
	info, err := validateOpenAIImageGIF(context.Background(), data)
	if err != nil || info.FrameDurationsMS[0] != 50 || info.FrameDurationsMS[1] != 0 {
		t.Fatalf("graphic control defaults were not reset: %+v %v", info, err)
	}
}

func TestOpenAIImageSpecialFormatsGIFRejectsInvalidAndBudgets(t *testing.T) {
	base := openAIImageSpecialFormatsGIF(t, 2)
	_, frames, err := openAIImageGIFScan(context.Background(), base)
	if err != nil {
		t.Fatal(err)
	}
	copyChange := func(change func([]byte)) []byte {
		data := bytes.Clone(base)
		change(data)
		return data
	}
	cases := map[string][]byte{
		"static":          openAIImageSpecialFormatsGIF(t, 1),
		"wrong header":    []byte("not a GIF file at all"),
		"corrupt":         []byte("GIF89a corrupt"),
		"byte budget":     append([]byte("GIF89a"), make([]byte, openAIImageGIFMaxBytes)...),
		"frame budget":    openAIImageSpecialFormatsGIF(t, 121),
		"width budget":    copyChange(func(data []byte) { binary.LittleEndian.PutUint16(data[6:8], 4097) }),
		"zero dimensions": copyChange(func(data []byte) { binary.LittleEndian.PutUint16(data[8:10], 0) }),
		"pixel budget": func() []byte {
			data := openAIImageSpecialFormatsGIF(t, 4)
			binary.LittleEndian.PutUint16(data[6:8], 4096)
			binary.LittleEndian.PutUint16(data[8:10], 4096)
			return data
		}(),
		"missing trailer":      bytes.Clone(base[:len(base)-1]),
		"trailing document":    append(bytes.Clone(base), base...),
		"trailing byte":        append(bytes.Clone(base), 0),
		"invalid LZW width":    copyChange(func(data []byte) { data[frames[0].dataStart-1] = 1 }),
		"bad LZW code":         copyChange(func(data []byte) { data[frames[0].dataStart+1] = 0xff }),
		"truncated data block": copyChange(func(data []byte) { data[frames[0].dataStart] = 255 }),
		"reserved control flags": copyChange(func(data []byte) {
			i := bytes.Index(data, []byte{0x21, 0xf9, 4})
			data[i+3] |= 0x80
		}),
		"user input animation": copyChange(func(data []byte) {
			i := bytes.Index(data, []byte{0x21, 0xf9, 4})
			data[i+3] |= 2
		}),
		"invalid disposal": copyChange(func(data []byte) {
			i := bytes.Index(data, []byte{0x21, 0xf9, 4})
			data[i+3] = 0x1c
		}),
		"bad transparency index": copyChange(func(data []byte) {
			i := bytes.Index(data, []byte{0x21, 0xf9, 4})
			data[i+3] |= 1
			data[i+6] = 255
		}),
		"duplicate unconsumed graphic control": func() []byte {
			i := bytes.Index(base, []byte{0x21, 0xf9, 4})
			data := append(bytes.Clone(base[:i]), base[i:i+8]...)
			return append(data, base[i:]...)
		}(),
		"truncated graphic control": func() []byte {
			i := bytes.Index(base, []byte{0x21, 0xf9, 4})
			return bytes.Clone(base[:i+7])
		}(),
		"unconsumed trailing graphic control": append(bytes.Clone(base[:len(base)-1]), 0x21, 0xf9, 4, 0, 0, 0, 0, 0, 0x3b),
		"invalid graphic control terminator": copyChange(func(data []byte) {
			i := bytes.Index(data, []byte{0x21, 0xf9, 4})
			data[i+7] = 1
		}),
		"invalid frame offset": copyChange(func(data []byte) {
			// Find the descriptor immediately before this frame's LZW width.
			i := bytes.LastIndex(data[:frames[0].dataStart], []byte{0x2c, 0, 0, 0, 0, 8, 0, 6, 0})
			data[i+1] = 8
		}),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := validateOpenAIImageGIF(context.Background(), data); err == nil {
				t.Fatal("invalid or over-budget animation accepted")
			}
		})
	}
}

func TestOpenAIImageSpecialFormatsGIFStreamingLZWValidation(t *testing.T) {
	encode := func(pixels []byte) []byte {
		var compressed bytes.Buffer
		writer := lzw.NewWriter(&compressed, lzw.LSB, 2)
		if _, err := writer.Write(pixels); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		data := []byte{byte(compressed.Len())}
		data = append(data, compressed.Bytes()...)
		return append(data, 0)
	}
	for name, pixels := range map[string][]byte{"too few": {0}, "too many": {0, 1, 0}, "bad palette": {0, 3}} {
		t.Run(name, func(t *testing.T) {
			data := encode(pixels)
			frame := openAIImageGIFFrame{width: 2, height: 1, palette: 2, literalWidth: 2, dataEnd: len(data)}
			if err := openAIImageGIFDecodeFrame(context.Background(), data, frame); err == nil {
				t.Fatal("invalid decoded frame accepted")
			}
		})
	}
}

func TestOpenAIImageSpecialFormatsGIFCancellationAndConcurrency(t *testing.T) {
	data := openAIImageSpecialFormatsGIF(t, 2)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := validateOpenAIImageGIF(ctx, data); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled validation: %v", err)
	}
	ctx, cancel = context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	if _, err := validateOpenAIImageGIF(ctx, data); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expired validation: %v", err)
	}
	// Occupy both slots: a waiting caller must be cancellable and must not
	// create a decoding worker which outlives the request.
	openAIImageGIFValidationSlots <- struct{}{}
	openAIImageGIFValidationSlots <- struct{}{}
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Millisecond)
	_, err := validateOpenAIImageGIF(ctx, data)
	cancel()
	<-openAIImageGIFValidationSlots
	<-openAIImageGIFValidationSlots
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("bounded concurrency wait: %v", err)
	}
	if _, err := validateOpenAIImageGIF(context.Background(), data); err != nil {
		t.Fatalf("slot leak after cancellation: %v", err)
	}
	var group sync.WaitGroup
	for i := 0; i < 8; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			if _, err := validateOpenAIImageGIF(context.Background(), data); err != nil {
				t.Error(err)
			}
		}()
	}
	group.Wait()
	if len(openAIImageGIFValidationSlots) != 0 {
		t.Fatal("validation semaphore leaked")
	}
}

// This context cancels itself after several Err checks, deterministically
// exercising cancellation within scanning and within a clear-code-only LZW read.
type openAIImageSpecialFormatsCountingContext struct {
	context.Context
	checks, maximum int
}

func (ctx *openAIImageSpecialFormatsCountingContext) Err() error {
	ctx.checks++
	if ctx.checks >= ctx.maximum {
		return context.Canceled
	}
	return nil
}

func TestOpenAIImageSpecialFormatsGIFDecoderAgreement(t *testing.T) {
	base := openAIImageSpecialFormatsGIF(t, 2)
	for offset := range base {
		for _, replacement := range []byte{0, 0x80, 0xff} {
			data := bytes.Clone(base)
			data[offset] = replacement
			info, err := validateOpenAIImageGIF(context.Background(), data)
			if err != nil {
				continue
			}
			decoded, err := gif.DecodeAll(bytes.NewReader(data))
			if err != nil {
				t.Fatalf("accepted file rejected by independent GIF decoder at byte %d: %v", offset, err)
			}
			if decoded.Config.Width != info.Width || decoded.Config.Height != info.Height || len(decoded.Image) != info.FrameCount {
				t.Fatal("GIF metadata differs from the independent decoder")
			}
			for i, delay := range decoded.Delay {
				if delay*10 != info.FrameDurationsMS[i] {
					t.Fatal("GIF timing differs from the independent decoder")
				}
			}
		}
	}
}

func TestOpenAIImageSpecialFormatsGIFPixelBoundary(t *testing.T) {
	for _, count := range []int{64, 65} {
		data := openAIImageSpecialFormatsGIF(t, count)
		binary.LittleEndian.PutUint16(data[6:8], 1000)
		binary.LittleEndian.PutUint16(data[8:10], 1000)
		info, err := validateOpenAIImageGIF(context.Background(), data)
		if count == 64 && (err != nil || info.DecodedPixels != openAIImageGIFMaxPixels) {
			t.Fatalf("exact pixel boundary: %+v %v", info, err)
		}
		if count == 65 && err == nil {
			t.Fatal("pixel budget exceeded")
		}
	}
}

func TestOpenAIImageSpecialFormatsGIFLocalPaletteAndSubrectangles(t *testing.T) {
	animation := &gif.GIF{LoopCount: 1, Config: image.Config{Width: 8, Height: 6}}
	for _, c := range []color.Color{color.Black, color.White} {
		frame := image.NewPaletted(image.Rect(2, 1, 4, 3), color.Palette{c, color.RGBA{R: 255, A: 255}})
		animation.Image = append(animation.Image, frame)
		animation.Delay = append(animation.Delay, 65535)
	}
	var out bytes.Buffer
	if err := gif.EncodeAll(&out, animation); err != nil {
		t.Fatal(err)
	}
	info, err := validateOpenAIImageGIF(context.Background(), out.Bytes())
	if err != nil || info.FrameCount != 2 || info.DurationMS != 1310700 || info.DecodedPixels != 96 {
		t.Fatalf("local palette and subrectangle animation: %+v %v", info, err)
	}
}

func TestOpenAIImageSpecialFormatsGIFMidOperationCancellation(t *testing.T) {
	data := openAIImageSpecialFormatsGIF(t, 20)
	ctx := &openAIImageSpecialFormatsCountingContext{Context: context.Background(), maximum: 30}
	if _, _, err := openAIImageGIFScan(ctx, data); !errors.Is(err, context.Canceled) {
		t.Fatalf("scan did not stop: %v", err)
	}
	// Three-bit clear codes (100b), with no emitted pixels, force the LZW
	// reader to ask the bounded ByteReader for more input repeatedly.
	payload := bytes.Repeat([]byte{0x24, 0x49, 0x92}, 512)
	var blocks []byte
	for len(payload) > 0 {
		n := len(payload)
		if n > 255 {
			n = 255
		}
		blocks = append(blocks, byte(n))
		blocks = append(blocks, payload[:n]...)
		payload = payload[n:]
	}
	blocks = append(blocks, 0)
	ctx = &openAIImageSpecialFormatsCountingContext{Context: context.Background(), maximum: 4}
	frame := openAIImageGIFFrame{width: 1, height: 1, palette: 2, literalWidth: 2, dataEnd: len(blocks)}
	if err := openAIImageGIFDecodeFrame(ctx, blocks, frame); !errors.Is(err, context.Canceled) {
		t.Fatalf("LZW decode did not stop: %v", err)
	}
}
