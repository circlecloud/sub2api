package service

import (
	"context"
	"encoding/base64"
	"errors"
	"maps"
	"mime"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
)

var excelFileDataURLHeader = regexp.MustCompile(`^data:([\w!#$&^.+-]+/[\w!#$&^.+-]+)?((?:;[\w-]+=[\w.+-]+)*);base64$`)

// rewriteExcelInputFiles validates the complete batch before making any uploads.
// Its returned body is the request-local recovery source, independent of picture
// cache/refresh/degradation. do carries this request's parent identity and proxy.
func rewriteExcelInputFiles(ctx context.Context, original map[string]any, maxBytes int64, uploadTimeout time.Duration, headers http.Header, do func(*http.Request) (*http.Response, error)) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	items, ok := original["input"].([]any)
	if !ok {
		return original, nil
	}
	type pendingFile struct {
		target          map[string]any
		name, mediaType string
		data            []byte
	}
	var pending []pendingFile
	var encodedTotal, decodedTotal int64
	rewritten := make([]any, len(items))
	for i, value := range items {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rewritten[i] = value
		item, ok := value.(map[string]any)
		if !ok {
			continue
		}
		if kind, exists := item["type"]; exists && kind != "message" {
			continue
		}
		content, ok := item["content"].([]any)
		if !ok {
			continue
		}
		parts := append([]any(nil), content...)
		for j, value := range content {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			part, ok := value.(map[string]any)
			if !ok || part["type"] != "input_file" {
				continue
			}
			if id, exists := part["file_id"]; exists {
				text, ok := id.(string)
				if !ok || strings.TrimSpace(text) == "" || len(text) > 1024 || strings.IndexFunc(text, unicode.IsControl) >= 0 {
					return nil, errors.New("input_file.file_id must be a non-empty valid string")
				}
				parts[j] = map[string]any{"type": "input_file", "file_id": text}
				continue
			}
			value, exists := part["file_data"]
			if !exists {
				continue
			} // Remote URLs remain untouched and are never fetched.
			if _, exists := part["file_url"]; exists {
				return nil, errors.New("input_file must not combine file_data and file_url")
			}
			name := "attachment.bin"
			if value, exists := part["filename"]; exists {
				var ok bool
				name, ok = value.(string)
				if !ok || name == "" || strings.IndexFunc(name, unicode.IsControl) >= 0 {
					return nil, errors.New("input_file.filename must be a string without control characters")
				}
			}
			payload, ok := value.(string)
			if !ok || payload == "" {
				return nil, errors.New("input_file.file_data must contain base64 data")
			}
			if maxBytes <= 0 || int64(len(payload)) > maxBytes-encodedTotal {
				return nil, errors.New("input_file.file_data exceeds the request size limit")
			}
			encodedTotal += int64(len(payload))
			mediaType := mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
			if mediaType == "" {
				mediaType = "application/octet-stream"
			}
			if strings.HasPrefix(payload, "data:") {
				header, encoded, found := strings.Cut(payload, ",")
				match := excelFileDataURLHeader.FindStringSubmatch(header)
				if !found || match == nil {
					return nil, errors.New("input_file.file_data must be a base64 data URL or bare base64")
				}
				if match[1] != "" {
					mediaType = match[1]
				} else {
					mediaType, _, _ = mime.ParseMediaType(mediaType)
				}
				mediaType += match[2]
				payload = encoded
			}
			// Check the decoded allocation before decoding, then require exact canonical encoding.
			decodedSize := int64(len(payload)/4) * 3
			if strings.HasSuffix(payload, "==") {
				decodedSize -= 2
			} else if strings.HasSuffix(payload, "=") {
				decodedSize--
			}
			if decodedSize > maxBytes-decodedTotal {
				return nil, errors.New("input_file.file_data exceeds the request size limit")
			}
			data, err := base64.StdEncoding.Strict().DecodeString(payload)
			if err != nil || len(data) == 0 || base64.StdEncoding.EncodeToString(data) != payload {
				return nil, errors.New("input_file.file_data must contain non-empty canonical base64")
			}
			decodedTotal += int64(len(data))
			if decodedTotal > maxBytes {
				return nil, errors.New("input_file.file_data exceeds the request size limit")
			}
			target := map[string]any{"type": "input_file"}
			parts[j] = target
			pending = append(pending, pendingFile{target: target, name: name, mediaType: mediaType, data: data})
		}
		cloned := maps.Clone(item)
		cloned["content"] = parts
		rewritten[i] = cloned
	}
	for _, file := range pending {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		uploadCtx, cancel := context.WithTimeout(ctx, uploadTimeout)
		id, err := uploadExcelAttachment(uploadCtx, file.name, file.mediaType, file.data, headers, do)
		cancel()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			return nil, err
		}
		if strings.IndexFunc(id, unicode.IsControl) >= 0 {
			return nil, &excelPictureUploadError{kind: "upload_invalid_response"}
		}
		file.target["file_id"] = id
	}
	result := maps.Clone(original)
	result["input"] = rewritten
	return result, nil
}
