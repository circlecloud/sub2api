package exceldashboard

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseRequestDisplayPreservesJSONAndDownloadsNestedAttachments(t *testing.T) {
	ctx := context.Background()
	const png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+nvxkAAAAASUVORK5CYII="
	const pdf = "JVBERi0xLjcK"
	const imageURL = `"DATA:IMAGE/PNG;BASE64,` + png + `"`
	const escapedPNG = `"` + `\u0069VBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8\/x8AAwMCAO+nvxkAAAAASUVORK5CYII="`
	const pdfURL = `"data:application/pdf;name=notes%20draft.pdf;base64,` + pdf + `"`
	const barePDF = `"` + pdf + `"`
	const document = `"` + `JVBERi0xLjUK` + `"`
	const gif = "R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7"
	const b64JSON = `"` + gif + `"`
	large := bytes.Repeat([]byte{0x00, 0x01, 0x02}, requestDisplayBinaryThreshold/3)
	largeURL := `"data:application/zip;base64,` + base64.StdEncoding.EncodeToString(large) + `"`
	raw := " \r\n" + `{
  "model" : "gpt-4.1",
  "input": [{"type":"message", "role":"user", "content":[
    {"image_url":` + imageURL + `, "type":"input_image"},
    {"type":"input_file", "file_data" : ` + pdfURL + `, "filename":"../../draft.pdf"},
    {"file_data": ` + barePDF + `, "type":"input_file", "filename":"C:\\tmp\\答案.pdf"},
    {"image_url":"https://example.invalid/my-image.png?x=1#part", "type":"input_image"}
  ]}],
  "messages": [{"role":"user","content":[
    {"source":{"data" : ` + escapedPNG + `, "type":"base64", "media_type":"IMAGE/PNG"}, "type":"image"},
    {"source":{"type":"base64", "data":` + document + `, "media_type":"application/pdf"}, "type":"document"}
  ]}],
  "tool/result~item" : {"image_base64": "c21hbGw=", "image\u005fbase64": "YQ==", "b64_json":` + b64JSON + `},
  "trace": {"output_url" : ` + largeURL + `},
  "items": [900719925474099312345678900, -0, 6.022e+023, 1e100000, "\u5c3e\u90e8\/"],
  "items": "\\u0041"
}` + "\t\n"
	source := []byte(raw)
	view, data, err := parseRequestDisplay(ctx, source, "")
	require.NoError(t, err)
	require.Nil(t, data)
	require.Equal(t, raw, string(source))
	require.True(t, json.Valid([]byte(view.Text)))

	pngBytes, err := base64.StdEncoding.DecodeString(png)
	require.NoError(t, err)
	gifBytes, err := base64.StdEncoding.DecodeString(gif)
	require.NoError(t, err)
	expected := []struct {
		path, filename, mediaType string
		encoded                   string
		data                      []byte
	}{
		{"/input/0/content/0/image_url", "attachment-1.png", "image/png", imageURL, pngBytes},
		{"/input/0/content/1/file_data", "draft.pdf", "application/pdf", pdfURL, []byte("%PDF-1.7\n")},
		{"/input/0/content/2/file_data", "答案.pdf", requestDisplayDefaultMedia, barePDF, []byte("%PDF-1.7\n")},
		{"/messages/0/content/0/source/data", "attachment-4.png", "image/png", escapedPNG, pngBytes},
		{"/messages/0/content/1/source/data", "attachment-5.pdf", "application/pdf", document, []byte("%PDF-1.5\n")},
		{"/tool~1result~0item/image_base64", "attachment-6.bin", requestDisplayDefaultMedia, `"c21hbGw="`, []byte("small")},
		{"/tool~1result~0item/image_base64", "attachment-7.bin", requestDisplayDefaultMedia, `"YQ=="`, []byte("a")},
		{"/tool~1result~0item/b64_json", "attachment-8.gif", "image/gif", b64JSON, gifBytes},
		{"/trace/output_url", "attachment-9.bin", "application/zip", largeURL, large},
	}
	require.Len(t, view.Attachments, len(expected))
	expectedText := raw
	for i, want := range expected {
		id := fmt.Sprint(i + 1)
		attachment := RequestAttachment{ID: id, Path: want.path, Filename: want.filename,
			MediaType: want.mediaType, Size: int64(len(want.data)), Status: "ready"}
		require.Equal(t, attachment, view.Attachments[i])
		expectedText = strings.Replace(expectedText, want.encoded,
			fmt.Sprintf(`"[attachment %s; %s; %d bytes]"`, id, want.mediaType, len(want.data)), 1)

		download, content, err := parseRequestDisplay(ctx, source, id)
		require.NoError(t, err)
		require.Equal(t, RequestDisplay{Attachments: []RequestAttachment{attachment}}, download)
		require.Equal(t, want.data, content)
	}
	require.Equal(t, expectedText, view.Text)
}

func TestParseRequestDisplayRecognizesExplicitFileDeclarations(t *testing.T) {
	const raw = `[
  {"type":"document","encoding":"base64","data":"aGVsbG8=","mime_type":"text/plain","filename":"../notes\r\n.txt"},
  {"type":"file","file":{"filename":"document.pdf","file_data":"data:application/pdf;base64,JVBERi0xLjcK"}},
  {"type":"input_file","file_url":"https://example.invalid/p.pdf"}
]`
	view, _, err := parseRequestDisplay(context.Background(), []byte(raw), "")
	require.NoError(t, err)
	require.Equal(t, []RequestAttachment{
		{ID: "1", Path: "/0/data", Filename: "notes__.txt", MediaType: "text/plain", Size: 5, Status: "ready"},
		{ID: "2", Path: "/1/file/file_data", Filename: "document.pdf", MediaType: "application/pdf", Size: 9, Status: "ready"},
	}, view.Attachments)
	require.Contains(t, view.Text, `"file_url":"https://example.invalid/p.pdf"`)
}

func TestParseRequestDisplayLeavesOrdinaryJSONUntouched(t *testing.T) {
	ctx := context.Background()
	long := strings.Repeat("QUFB", requestDisplayBinaryThreshold/4+1)
	// The URL threshold applies to the encoded URL, including its header.
	const header = "data:text/plain;base64,"
	belowThreshold := strings.Repeat("QUFB", (requestDisplayBinaryThreshold-len(header))/4)
	require.Less(t, len(header)+len(belowThreshold), requestDisplayBinaryThreshold)
	cases := []string{
		" \r\n{ " + `"prompt":"` + long + `", "data": "` + long + `", "type":"image", "image_url":"https:\/\/example.invalid/a.png", "file_url":"https://example.invalid/p.pdf", "file_data":"JVBERi0xLjcK", "small":"` + header + belowThreshold + `", "svg":"data:image/svg+xml,%3Csvg%3E", "percent":"data:text/plain,` + long + `", "media_parameter":"data:image/png;base64_note=example,ordinary", "longLink":"https://example.invalid/p/` + long + `" }` + "\t\n",
		`{"input":[{"type":"input_image","data":"YQ=="}],"custom":{"encoding":"base64","data":"` + long + `","type":[]},"number":-0.000e+00,"text":"\ud800\/\u003c\n","name":"甲"}`,
		" \t-123456789123456789.123e-12345678912345678\n",
		`"\u4f60\u597d\n\t\/"`,
		"\r\nnull ",
	}
	for i, raw := range cases {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			view, data, err := parseRequestDisplay(ctx, []byte(raw), "")
			require.NoError(t, err)
			require.Equal(t, raw, view.Text)
			require.Equal(t, []RequestAttachment{}, view.Attachments)
			require.Nil(t, data)
		})
	}
}

func TestParseRequestDisplayRejectsInvalidBase64WithoutPartialDownloads(t *testing.T) {
	ctx := context.Background()
	chunkWithPadding := strings.Repeat("QUFB", requestDisplayChunk/4-1) + "YQ==" + "QUFB"
	raw := []byte(`[
  {"type":"input_image","image_url":"data:image/png;base64,"},
  {"image_url":"data:image/png;base64XAAAA"},
  {"image_base64":""},
  {"b64_json":"Zh=="},
  {"type":"input_file","file_data":"YWJj!!!!"},
  {"type":"input_file","file_data":"data:application/pdf;base64,YQ"},
  {"type":"image","encoding":"base64","data":"YWJj\r\n\r\n"},
  {"type":"document","source":{"type":"base64","data":"YQ--","media_type":"application/pdf"}},
  {"image_base64":"` + chunkWithPadding + `"},
  {"image_base64":"YQ==", "filename":".."}
]`)
	view, data, err := parseRequestDisplay(ctx, raw, "")
	require.NoError(t, err)
	require.Nil(t, data)
	require.Len(t, view.Attachments, 10)
	require.NotContains(t, view.Text, chunkWithPadding)
	require.NotContains(t, view.Text, "YWJj!!!!")
	for i, attachment := range view.Attachments[:9] {
		id := fmt.Sprint(i + 1)
		require.Equal(t, id, attachment.ID)
		require.Equal(t, "invalid", attachment.Status)
		require.Zero(t, attachment.Size)
		require.Contains(t, view.Text, `"[attachment `+id+`; invalid_base64]"`)
		download, content, err := parseRequestDisplay(ctx, raw, id)
		require.ErrorIs(t, err, ErrNotFound)
		require.Empty(t, download.Attachments)
		require.Nil(t, content)
	}
	attachment := view.Attachments[9]
	require.Equal(t, "attachment-10.bin", attachment.Filename)
	require.Equal(t, "ready", attachment.Status)
	_, content, err := parseRequestDisplay(ctx, raw, "10")
	require.NoError(t, err)
	require.Equal(t, []byte("a"), content)
	for _, id := range []string{"0", "01", "11", "other"} {
		_, content, err := parseRequestDisplay(ctx, raw, id)
		require.ErrorIs(t, err, ErrNotFound)
		require.Nil(t, content)
	}
}

func TestParseRequestDisplayLimitsAndMalformedJSON(t *testing.T) {
	ctx := context.Background()
	cases := map[string][]byte{
		"depth":       []byte(strings.Repeat("[", maxRequestDisplayDepth+1) + "0" + strings.Repeat("]", maxRequestDisplayDepth+1)),
		"entries":     []byte("[" + strings.Repeat("0,", maxRequestDisplayEntries) + "0]"),
		"attachments": []byte("[" + strings.Repeat(`"data:image/png;base64,YQ==",`, maxRequestDisplayAttachments) + `"data:image/png;base64,YQ=="]`),
		"path":        []byte(`{"` + strings.Repeat("~", maxRequestDisplayPathBytes/2+1) + `":"data:image/png;base64,YQ=="}`),
	}
	for name, source := range cases {
		t.Run(name, func(t *testing.T) {
			for _, id := range []string{"", "1"} {
				view, data, err := parseRequestDisplay(ctx, source, id)
				require.ErrorIs(t, err, errRequestDisplayLimit)
				require.Empty(t, view)
				require.Nil(t, data)
			}
		})
	}
	for _, raw := range []string{"", `{1:2}`, `{"a" 1}`, `{"a":1,}`, `[1,]`, `{"image_base64":"YQ=="`, `{"image_base64":"YQ=="} true`, `"\x00"`, "\"\xff\""} {
		for _, id := range []string{"", "1"} {
			view, data, err := parseRequestDisplay(ctx, []byte(raw), id)
			require.Errorf(t, err, "malformed JSON %q", raw)
			require.Empty(t, view)
			require.Nil(t, data)
		}
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, _, err := parseRequestDisplay(cancelled, []byte(`{"image_base64":"YQ=="}`), "")
	require.ErrorIs(t, err, context.Canceled)
}

func TestParseRequestDisplayRootAttachmentAndEncodedURLThreshold(t *testing.T) {
	ctx := context.Background()
	view, _, err := parseRequestDisplay(ctx, []byte(`"\u0064ata:image/png;base64,YQ=="`), "")
	require.NoError(t, err)
	require.Equal(t, `"[attachment 1; image/png; 1 bytes]"`, view.Text)
	require.Len(t, view.Attachments, 1)
	require.Empty(t, view.Attachments[0].Path)

	const header = "data:text/plain;name=a;base64,"
	// Pick a parameter so the encoded URL is exactly 64 KiB.
	prefix := strings.Replace(header, "name=a", "name="+strings.Repeat("a", 1+(4-len(header)%4)%4), 1)
	value := prefix + strings.Repeat("QUFB", (requestDisplayBinaryThreshold-len(prefix))/4)
	require.Len(t, value, requestDisplayBinaryThreshold)
	view, _, err = parseRequestDisplay(ctx, []byte(`{"inline":"`+value+`"}`), "")
	require.NoError(t, err)
	require.Len(t, view.Attachments, 1)
	require.Equal(t, "text/plain", view.Attachments[0].MediaType)
	require.Equal(t, "ready", view.Attachments[0].Status)
}
