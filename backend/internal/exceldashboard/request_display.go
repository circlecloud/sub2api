package exceldashboard

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxRequestDisplayInputBytes   = 64 << 20
	maxRequestDisplayDepth        = 256
	maxRequestDisplayEntries      = 128 << 10
	maxRequestDisplayAttachments  = 1024
	maxRequestDisplayPathBytes    = 4096
	requestDisplayBinaryThreshold = 64 << 10
	requestDisplayChunk           = 32 << 10
	requestDisplayDefaultMedia    = "application/octet-stream"
)

// RequestDisplay contains a projection of the captured JSON and its local attachments.
type RequestDisplay struct {
	Text        string              `json:"text"`
	Attachments []RequestAttachment `json:"attachments"`
}

// RequestAttachment describes a binary field at a JSON pointer in the captured request.
type RequestAttachment struct {
	ID        string `json:"id"`
	Path      string `json:"path"`
	Filename  string `json:"filename"`
	MediaType string `json:"media_type"`
	Size      int64  `json:"size"`
	Status    string `json:"status"`
}

var (
	errRequestDisplayJSON = errors.New("invalid request display JSON")

	requestDisplayPointerEscaper = strings.NewReplacer("~", "~0", "/", "~1")
	requestDisplayMediaPattern   = regexp.MustCompile(`^[A-Za-z0-9!#$&^_.+-]+/[A-Za-z0-9!#$&^_.+-]+$`)
	requestDisplayDataHeader     = regexp.MustCompile(`^([A-Za-z0-9!#$&^_.+-]+/[A-Za-z0-9!#$&^_.+-]+)?(?:;[A-Za-z0-9!#$&^_.+-]+=[A-Za-z0-9!#$&^_.+%-]+)*$`)
)

// parseRequestDisplay substitutes only the raw JSON string spans of binary fields.
// With an attachment ID it returns only the selected metadata and decoded bytes.
func parseRequestDisplay(ctx context.Context, source []byte, attachmentID string) (RequestDisplay, []byte, error) {
	if err := ctx.Err(); err != nil {
		return RequestDisplay{}, nil, err
	}
	if len(source) > maxRequestDisplayInputBytes {
		return RequestDisplay{}, nil, errRequestDisplayLimit
	}
	if !utf8.Valid(source) {
		return RequestDisplay{}, nil, errRequestDisplayJSON
	}

	decoder := json.NewDecoder(requestDisplayTokenReader{ctx: ctx, Reader: bytes.NewReader(source)})
	decoder.UseNumber()
	p := requestDisplayParser{ctx: ctx, source: source, decoder: decoder}
	if err := p.readValue("", 0); err != nil {
		return RequestDisplay{}, nil, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		if err == nil {
			err = errRequestDisplayJSON
		}
		return RequestDisplay{}, nil, err
	}
	// A large inline field can leave a large buffer in the decoder.
	p.decoder = nil

	view := requestDisplayProjection{
		requestDisplayParser: &p,
		attachmentID:         attachmentID,
		display:              RequestDisplay{Attachments: make([]RequestAttachment, 0)},
	}
	if err := view.visit(0, nil, requestDisplayHints{}); err != nil {
		return RequestDisplay{}, nil, err
	}
	if err := ctx.Err(); err != nil {
		return RequestDisplay{}, nil, err
	}
	if attachmentID != "" {
		if len(view.display.Attachments) != 1 || view.display.Attachments[0].Status != "ready" {
			return RequestDisplay{}, nil, ErrNotFound
		}
		return view.display, view.binary, nil
	}
	if view.outputOffset == 0 {
		view.display.Text = string(source)
	} else {
		view.text.Write(source[view.outputOffset:])
		view.display.Text = view.text.String()
	}
	return view.display, nil, nil
}

// Limit work between cancellation checks even when reading one large JSON token.
type requestDisplayTokenReader struct {
	ctx context.Context
	io.Reader
}

func (r requestDisplayTokenReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p[:min(len(p), requestDisplayChunk)])
}

// next is the first node after the subtree. String spans include their quotes.
type requestDisplayNode struct {
	key        string
	start, end int
	next       int
	kind       byte
}

type requestDisplayParser struct {
	ctx     context.Context
	source  []byte
	decoder *json.Decoder
	nodes   []requestDisplayNode
}

func (p *requestDisplayParser) readValue(key string, depth int) error {
	if err := p.ctx.Err(); err != nil {
		return err
	}
	if depth > maxRequestDisplayDepth || len(p.nodes) >= maxRequestDisplayEntries {
		return errRequestDisplayLimit
	}
	start := int(p.decoder.InputOffset())
	token, err := p.decoder.Token()
	if err != nil {
		return err
	}
	index := len(p.nodes)
	p.nodes = append(p.nodes, requestDisplayNode{key: key})
	switch token := token.(type) {
	case json.Delim:
		if token != '{' && token != '[' {
			return errRequestDisplayJSON
		}
		p.nodes[index].kind = byte(token)
		for p.decoder.More() {
			childKey := ""
			if token == '{' {
				value, err := p.decoder.Token()
				if err != nil {
					return err
				}
				childKey = value.(string)
			}
			if err := p.readValue(childKey, depth+1); err != nil {
				return err
			}
		}
		if _, err := p.decoder.Token(); err != nil {
			return err
		}
	case string:
		end := int(p.decoder.InputOffset())
		start += bytes.IndexByte(p.source[start:end], '"')
		p.nodes[index].kind = '"'
		p.nodes[index].start, p.nodes[index].end = start, end
	}
	p.nodes[index].next = len(p.nodes)
	return p.ctx.Err()
}

func (p *requestDisplayParser) stringValue(node requestDisplayNode) []byte {
	value := p.source[node.start+1 : node.end-1]
	if bytes.IndexByte(value, '\\') < 0 {
		return value
	}
	// The token pass already validated the string syntax.
	var decoded string
	_ = json.Unmarshal(p.source[node.start:node.end], &decoded)
	return []byte(decoded)
}

type requestDisplayRole uint8

const (
	requestDisplayImage requestDisplayRole = 1 << iota
	requestDisplayFile
)

type requestDisplayHints struct {
	role      requestDisplayRole
	base64    bool
	mediaType string
	filename  string
}

func (p *requestDisplayParser) objectHints(index int, role requestDisplayRole) (requestDisplayHints, error) {
	hints := requestDisplayHints{role: role}
	for i := index + 1; i < p.nodes[index].next; i = p.nodes[i].next {
		if err := p.ctx.Err(); err != nil {
			return requestDisplayHints{}, err
		}
		node := p.nodes[i]
		if node.kind != '"' || node.end-node.start > 4096 {
			continue
		}
		switch node.key {
		case "type":
			switch string(p.stringValue(node)) {
			case "image", "input_image", "image_url":
				hints.role |= requestDisplayImage
			case "document", "file", "input_file":
				hints.role |= requestDisplayFile
			case "base64":
				hints.base64 = true
			}
		case "encoding":
			hints.base64 = hints.base64 || bytes.Equal(p.stringValue(node), []byte("base64"))
		case "media_type", "mime_type":
			media := normalizeRequestDisplayMedia(p.stringValue(node))
			switch {
			case strings.HasPrefix(media, "image/"):
				hints.role |= requestDisplayImage
			case media == "application/pdf", media == requestDisplayDefaultMedia:
				hints.role |= requestDisplayFile
			}
			if hints.mediaType == "" || (node.key == "media_type" && media != "") {
				hints.mediaType = media
			}
		case "filename":
			if hints.filename == "" {
				hints.filename = safeRequestDisplayFilename(string(p.stringValue(node)))
			}
		}
	}
	return hints, nil
}

func normalizeRequestDisplayMedia(value []byte) string {
	if len(value) > 255 || !requestDisplayMediaPattern.Match(value) {
		return ""
	}
	return strings.ToLower(string(value))
}

func safeRequestDisplayFilename(value string) string {
	name := path.Base(strings.ReplaceAll(value, `\`, "/"))
	if name == "/" {
		return ""
	}
	name = strings.Map(func(c rune) rune {
		if unicode.IsControl(c) || unicode.Is(unicode.Cf, c) || strings.ContainsRune(`/\:*?"<>|`, c) {
			return '_'
		}
		return c
	}, name)
	name = strings.TrimRight(strings.TrimSpace(name), ". ")
	if name == "" || len(name) > 200 {
		return ""
	}
	return name
}

func requestDisplayFilename(filename, id, mediaType string) string {
	if filename != "" {
		return filename
	}
	extension := map[string]string{
		"image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif",
		"image/webp": ".webp", "image/avif": ".avif", "image/bmp": ".bmp",
		"image/svg+xml": ".svg", "image/tiff": ".tiff", "image/heic": ".heic",
		"image/heif": ".heif", "image/x-icon": ".ico", "application/pdf": ".pdf", "text/plain": ".txt",
	}[mediaType]
	if extension == "" {
		extension = ".bin"
	}
	return "attachment-" + id + extension
}

type requestDisplayProjection struct {
	*requestDisplayParser
	attachmentID string
	display      RequestDisplay
	binary       []byte
	count        int
	text         strings.Builder
	outputOffset int
}

func (p *requestDisplayProjection) visit(index int, parts []string, parent requestDisplayHints) error {
	if err := p.ctx.Err(); err != nil {
		return err
	}
	node := p.nodes[index]
	switch node.kind {
	case '"':
		return p.inspectString(node, parts, parent)
	case '{':
		var role requestDisplayRole
		switch node.key {
		case "source":
			role = parent.role
		case "input_file":
			role = requestDisplayFile
		case "file":
			role = parent.role & requestDisplayFile
		}
		hints, err := p.objectHints(index, role)
		if err != nil {
			return err
		}
		for i := index + 1; i < node.next; i = p.nodes[i].next {
			if err := p.visit(i, append(parts, p.nodes[i].key), hints); err != nil {
				return err
			}
		}
	case '[':
		for i, item := index+1, 0; i < node.next; i, item = p.nodes[i].next, item+1 {
			if err := p.visit(i, append(parts, strconv.Itoa(item)), requestDisplayHints{}); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *requestDisplayProjection) inspectString(node requestDisplayNode, parts []string, hints requestDisplayHints) error {
	declaredData := node.key == "data" && hints.base64
	explicitImage := node.key == "image_base64" || node.key == "b64_json" || (declaredData && hints.role&requestDisplayImage != 0)
	explicit := explicitImage || ((node.key == "file_data" || declaredData) && hints.role&requestDisplayFile != 0)
	if !explicit {
		// The first five decoded bytes can occupy up to 30 raw JSON bytes.
		raw := p.source[node.start+1 : node.end-1]
		prefix := raw[:min(len(raw), 30)]
		if !requestDisplayHasDataPrefix(prefix) && bytes.IndexByte(prefix, '\\') < 0 {
			return nil
		}
	}
	value := p.stringValue(node)
	payload, media, binary := requestDisplayCandidate(value, hints.mediaType, explicit)
	if !binary {
		return nil
	}
	p.count++
	if p.count > maxRequestDisplayAttachments {
		return errRequestDisplayLimit
	}
	pointer, err := requestDisplayPointer(parts)
	if err != nil {
		return err
	}
	id := strconv.Itoa(p.count)
	if p.attachmentID != "" && p.attachmentID != id {
		return nil
	}

	sniffImage := explicitImage && hints.mediaType == "" && !requestDisplayHasDataPrefix(value)
	data, size, detectedMedia, err := decodeRequestDisplayBase64(p.ctx, payload, p.attachmentID == id, sniffImage)
	if err != nil {
		return err
	}
	if detectedMedia != "" {
		media = detectedMedia
	}
	attachment := RequestAttachment{
		ID:        id,
		Path:      pointer,
		Filename:  requestDisplayFilename(hints.filename, id, media),
		MediaType: media,
		Size:      size,
		Status:    "invalid",
	}
	if size > 0 {
		attachment.Status = "ready"
	}
	p.display.Attachments = append(p.display.Attachments, attachment)
	if p.attachmentID != "" {
		p.binary = data
		return nil
	}

	p.text.Write(p.source[p.outputOffset:node.start])
	if attachment.Status == "ready" {
		fmt.Fprintf(&p.text, `"[attachment %s; %s; %d bytes]"`, id, media, size)
	} else {
		fmt.Fprintf(&p.text, `"[attachment %s; invalid_base64]"`, id)
	}
	p.outputOffset = node.end
	return nil
}

func requestDisplayPointer(parts []string) (string, error) {
	var pointer strings.Builder
	for _, part := range parts {
		if pointer.Len()+1+len(part) > maxRequestDisplayPathBytes {
			return "", errRequestDisplayLimit
		}
		pointer.WriteByte('/')
		_, _ = requestDisplayPointerEscaper.WriteString(&pointer, part)
		if pointer.Len() > maxRequestDisplayPathBytes {
			return "", errRequestDisplayLimit
		}
	}
	return pointer.String(), nil
}

func requestDisplayHasDataPrefix(value []byte) bool {
	return len(value) >= 5 && bytes.EqualFold(value[:5], []byte("data:"))
}

func requestDisplayCandidate(value []byte, declaredMedia string, explicit bool) ([]byte, string, bool) {
	if declaredMedia == "" {
		declaredMedia = requestDisplayDefaultMedia
	}
	if !requestDisplayHasDataPrefix(value) {
		return value, declaredMedia, explicit
	}
	image := len(value) >= 11 && bytes.EqualFold(value[5:11], []byte("image/"))
	if !image && !explicit && len(value) < requestDisplayBinaryThreshold {
		return nil, "", false
	}
	header, payload, hasComma := bytes.Cut(value[5:], []byte(","))
	const headerLimit = 1024
	if len(header) >= 7 && bytes.EqualFold(header[len(header)-7:], []byte(";base64")) {
		if hasComma && len(header) <= headerLimit {
			if match := requestDisplayDataHeader.FindSubmatch(header[:len(header)-7]); match != nil {
				if media := normalizeRequestDisplayMedia(match[1]); media != "" {
					declaredMedia = media
				}
				return payload, declaredMedia, true
			}
		}
		return nil, declaredMedia, true
	}
	return nil, declaredMedia, explicit || requestDisplayHasBase64Marker(header[:min(len(header), headerLimit)])
}

func requestDisplayHasBase64Marker(header []byte) bool {
	for {
		_, rest, found := bytes.Cut(header, []byte(";"))
		if !found {
			return false
		}
		parameter, _, _ := bytes.Cut(rest, []byte(";"))
		parameter = bytes.TrimSpace(parameter)
		if len(parameter) >= 6 && bytes.EqualFold(parameter[:6], []byte("base64")) && bytes.IndexByte(parameter, '=') < 0 {
			return true
		}
		header = rest
	}
}

func decodeRequestDisplayBase64(ctx context.Context, value []byte, keep, sniffImage bool) ([]byte, int64, string, error) {
	if len(value) == 0 || len(value)%4 != 0 {
		return nil, 0, "", nil
	}
	encoding := base64.StdEncoding.Strict()
	var scratch [requestDisplayChunk * 3 / 4]byte
	var data []byte
	if keep {
		data = make([]byte, encoding.DecodedLen(len(value)))
	}
	var detectedMedia string
	size := 0
	for len(value) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, 0, "", err
		}
		chunk := value[:min(len(value), requestDisplayChunk)]
		value = value[len(chunk):]
		// The standard decoder ignores CR and LF, and each standalone chunk
		// permits terminal padding. The full field must be canonical base64.
		if bytes.IndexAny(chunk, "\r\n") >= 0 || (len(value) != 0 && bytes.IndexByte(chunk, '=') >= 0) {
			return nil, 0, "", nil
		}
		dst := scratch[:]
		if keep {
			dst = data[size:]
		}
		n, err := encoding.Decode(dst, chunk)
		if err != nil {
			return nil, 0, "", nil
		}
		if sniffImage && size == 0 {
			detectedMedia = requestDisplayRasterMediaType(dst[:n])
		}
		size += n
	}
	if keep {
		data = data[:size]
	}
	return data, int64(size), detectedMedia, nil
}
