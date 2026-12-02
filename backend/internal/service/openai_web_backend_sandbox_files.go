package service

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/xml"
	"io"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode"
)

type openAIWebEditableFileCandidate struct {
	Pointer  openAIImagePointerInfo
	Sandbox  *openAIWebSandboxReference
	Filename string
}

func (c openAIWebEditableFileCandidate) identity() string {
	if c.Sandbox != nil {
		return c.Sandbox.ConversationID + "\x00" + c.Sandbox.Path
	}
	return c.Pointer.identityKey()
}

func collectOpenAIWebEditableFileCandidates(messages []map[string]any, conversationID string) []openAIWebEditableFileCandidate {
	var result []openAIWebEditableFileCandidate
	seen := make(map[string]bool)
	// Existing file-service and sediment assets retain priority over sandbox.
	var visit func(any, int)
	visit = func(value any, depth int) {
		if depth > 12 {
			return
		}
		switch item := value.(type) {
		case []any:
			for i, v := range item {
				if i >= 256 {
					break
				}
				visit(v, depth+1)
			}
		case map[string]any:
			pointer, _ := item["asset_pointer"].(string)
			if pointer == "" {
				pointer, _ = item["pointer"].(string)
			}
			downloadURL, _ := item["download_url"].(string)
			if pointer != "" || downloadURL != "" {
				if strings.HasPrefix(pointer, "file-service://") || strings.HasPrefix(pointer, "sediment://") || pointer == "" && downloadURL != "" {
					name, _ := item["name"].(string)
					if name == "" {
						name, _ = item["filename"].(string)
					}
					if name == "" && downloadURL != "" {
						if parsed, err := url.Parse(downloadURL); err == nil {
							name = path.Base(parsed.Path)
						}
					}
					candidate := openAIWebEditableFileCandidate{Pointer: openAIImagePointerInfo{Pointer: pointer, DownloadURL: downloadURL}, Filename: name}
					if !seen[candidate.identity()] {
						result = append(result, candidate)
						seen[candidate.identity()] = true
					}
				}
			}
			for _, key := range []string{"parts", "content", "attachments"} {
				visit(item[key], depth+1)
			}
		}
	}
	for _, message := range messages {
		if content, ok := openAIWebSandboxVisibleContent(message); ok {
			visit(content, 0)
		}
	}
	for _, reference := range collectOpenAIWebSandboxReferences(messages, conversationID) {
		ref := reference
		candidate := openAIWebEditableFileCandidate{Sandbox: &ref, Filename: path.Base(ref.Path)}
		if !seen[candidate.identity()] {
			result = append(result, candidate)
			seen[candidate.identity()] = true
		}
	}
	return result
}

func selectOpenAIWebEditableFileCandidates(kind EditableFileTaskKind, candidates []openAIWebEditableFileCandidate) (openAIWebEditableFileCandidate, openAIWebEditableFileCandidate, error) {
	var primary, bundle openAIWebEditableFileCandidate
	var unknown []openAIWebEditableFileCandidate
	for _, candidate := range candidates {
		extension := strings.ToLower(path.Ext(candidate.Filename))
		switch {
		case extension == ".zip":
			if bundle.identity() == "" {
				bundle = candidate
			}
		case kind == EditableFileTaskKindPPT && (extension == ".ppt" || extension == ".pptx"), kind == EditableFileTaskKindPSD && extension == ".psd":
			if primary.identity() == "" {
				primary = candidate
			}
		case extension == "" || extension == ".bin":
			unknown = append(unknown, candidate)
		}
	}
	// Legacy opaque file IDs have no filename. Their bytes still must pass the
	// same primary/ZIP validators; an arbitrary URL can never become success.
	for _, candidate := range unknown {
		if primary.identity() == "" && !strings.Contains(strings.ToLower(candidate.Pointer.Pointer), "zip") {
			primary = candidate
			continue
		}
		if bundle.identity() == "" && candidate.identity() != primary.identity() {
			bundle = candidate
		}
	}
	if primary.identity() == "" || bundle.identity() == "" || primary.identity() == bundle.identity() {
		return openAIWebEditableFileCandidate{}, openAIWebEditableFileCandidate{}, openAIWebSandboxFailure("missing_primary_or_zip")
	}
	return primary, bundle, nil
}

func pollOpenAIWebEditableFileCandidates(ctx context.Context, downloader *openAIWebSandboxDownloader, conversationID, userMessageID string, kind EditableFileTaskKind, tracker *openAIWebSandboxTracker) (openAIWebEditableFileCandidate, openAIWebEditableFileCandidate, error) {
	if !openAIWebSandboxValidID(conversationID) || tracker != nil && tracker.conversationID != "" && tracker.conversationID != conversationID {
		return openAIWebEditableFileCandidate{}, openAIWebEditableFileCandidate{}, openAIWebSandboxFailure("invalid_reference")
	}
	if tracker != nil {
		candidates := collectOpenAIWebEditableFileCandidates(tracker.activeMessages(), conversationID)
		if primary, bundle, err := selectOpenAIWebEditableFileCandidates(kind, candidates); err == nil {
			return primary, bundle, nil
		}
	}
	deadline := time.Now().Add(openAIEditableFileConversationPollTimeout)
	if parentDeadline, ok := ctx.Deadline(); ok && parentDeadline.Before(deadline) {
		deadline = parentDeadline
	}
	var lastErr error
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return openAIWebEditableFileCandidate{}, openAIWebEditableFileCandidate{}, err
		}
		body, err := downloader.ConversationDetail(conversationID)
		if err != nil {
			lastErr = err
		} else {
			messages := openAIWebSandboxActiveMessages(body, conversationID, userMessageID)
			primary, bundle, selectErr := selectOpenAIWebEditableFileCandidates(kind, collectOpenAIWebEditableFileCandidates(messages, conversationID))
			if selectErr == nil {
				return primary, bundle, nil
			}
			lastErr = selectErr
		}
		if ok, err := sleepOpenAIImageConversationPoll(ctx, deadline, openAIEditableFileConversationPollInterval); err != nil {
			return openAIWebEditableFileCandidate{}, openAIWebEditableFileCandidate{}, err
		} else if !ok {
			break
		}
	}
	if lastErr == nil {
		lastErr = openAIWebSandboxFailure("missing_primary_or_zip")
	}
	return openAIWebEditableFileCandidate{}, openAIWebEditableFileCandidate{}, lastErr
}

func (d *openAIWebSandboxDownloader) DownloadFile(conversationID string, candidate openAIWebEditableFileCandidate) ([]byte, error) {
	if candidate.Sandbox != nil {
		if candidate.Sandbox.ConversationID != conversationID {
			return nil, openAIWebSandboxFailure("invalid_reference")
		}
		return d.Download(*candidate.Sandbox, openAIEditableFileMaxDownloadBytes)
	}
	downloadURL := candidate.Pointer.DownloadURL
	if downloadURL == "" {
		var err error
		downloadURL, err = d.resolveLegacy(conversationID, candidate.Pointer.Pointer)
		if err != nil {
			return nil, err
		}
	}
	return d.get(downloadURL, openAIEditableFileMaxDownloadBytes, true, true)
}

// The returned suffix is based on verified bytes, so a legacy .ppt is never
// written as result.pptx and PSD bytes can never masquerade as a presentation.
func validateOpenAIWebEditableFilePrimary(ctx context.Context, kind EditableFileTaskKind, filename string, payload []byte, budget *openAIWebSandboxBudget) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if len(payload) == 0 || len(payload) > openAIEditableFileMaxDownloadBytes {
		return "", openAIWebSandboxFailure("invalid_file")
	}
	if filename != "" && (!isSafeSinglePathSegment(filename) || len(filename) > openAIWebSandboxMaxPathBytes || strings.ContainsAny(filename, "?#%") || strings.IndexFunc(filename, unicode.IsControl) >= 0) {
		return "", openAIWebSandboxFailure("invalid_file")
	}
	extension := strings.ToLower(path.Ext(filename))
	switch kind {
	case EditableFileTaskKindPPT:
		if extension != "" && extension != ".bin" && extension != ".ppt" && extension != ".pptx" {
			return "", openAIWebSandboxFailure("invalid_file_type")
		}
		if bytes.HasPrefix(payload, []byte("PK\x03\x04")) && extension != ".ppt" {
			if err := validateOpenAIWebPPTX(payload, budget); err != nil {
				return "", err
			}
			return ".pptx", nil
		}
		if extension != ".pptx" {
			if err := validateOpenAIWebPPT(ctx, payload); err == nil {
				return ".ppt", nil
			}
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
		}
	case EditableFileTaskKindPSD:
		if extension != "" && extension != ".bin" && extension != ".psd" {
			return "", openAIWebSandboxFailure("invalid_file_type")
		}
		if err := validateOpenAIWebPSD(ctx, payload, budget); err != nil {
			return "", err
		}
		return ".psd", nil
	default:
		return "", openAIWebSandboxFailure("invalid_file_type")
	}
	return "", openAIWebSandboxFailure("invalid_file")
}

func validateOpenAIWebEditableFileZIP(ctx context.Context, kind EditableFileTaskKind, payload []byte, budget *openAIWebSandboxBudget) error {
	found := false
	err := budget.archiveEntries(payload, func(file *zip.File, data []byte) error {
		extension := strings.ToLower(path.Ext(file.Name))
		if kind == EditableFileTaskKindPPT && (extension == ".ppt" || extension == ".pptx") || kind == EditableFileTaskKindPSD && extension == ".psd" {
			if _, err := validateOpenAIWebEditableFilePrimary(ctx, kind, path.Base(file.Name), data, budget); err != nil {
				return err
			}
			found = true
		}
		return nil
	})
	if err != nil {
		return err
	}
	if !found {
		return openAIWebSandboxFailure("missing_primary_in_zip")
	}
	return nil
}

func validateOpenAIWebPPTX(payload []byte, budget *openAIWebSandboxBudget) error {
	var contentTypes, relationships, presentation bool
	err := budget.archiveEntries(payload, func(file *zip.File, data []byte) error {
		if strings.EqualFold(path.Base(file.Name), "vbaProject.bin") {
			return openAIWebSandboxFailure("invalid_file_type")
		}
		switch file.Name {
		case "[Content_Types].xml":
			return scanOpenAIWebEditableXML(data, "Types", func(start xml.StartElement) {
				if start.Name.Local == "Override" && start.Name.Space == "http://schemas.openxmlformats.org/package/2006/content-types" {
					part, contentType := "", ""
					for _, attr := range start.Attr {
						if attr.Name.Local == "PartName" {
							part = attr.Value
						}
						if attr.Name.Local == "ContentType" {
							contentType = attr.Value
						}
					}
					if part == "/ppt/presentation.xml" && contentType == "application/vnd.openxmlformats-officedocument.presentationml.presentation.main+xml" {
						contentTypes = true
					}
				}
			})
		case "_rels/.rels":
			return scanOpenAIWebEditableXML(data, "Relationships", func(start xml.StartElement) {
				if start.Name.Local != "Relationship" || start.Name.Space != "http://schemas.openxmlformats.org/package/2006/relationships" {
					return
				}
				target, relationshipType, mode := "", "", ""
				for _, attr := range start.Attr {
					switch attr.Name.Local {
					case "Target":
						target = attr.Value
					case "Type":
						relationshipType = attr.Value
					case "TargetMode":
						mode = attr.Value
					}
				}
				if (target == "ppt/presentation.xml" || target == "/ppt/presentation.xml") && (relationshipType == "http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" || relationshipType == "http://purl.oclc.org/ooxml/officeDocument/relationships/officeDocument") && (mode == "" || mode == "Internal") {
					relationships = true
				}
			})
		case "ppt/presentation.xml":
			if err := scanOpenAIWebEditableXML(data, "presentation", nil); err != nil {
				return err
			}
			presentation = true
		default:
			if strings.HasSuffix(file.Name, ".rels") {
				return scanOpenAIWebEditableXML(data, "Relationships", nil)
			}
			if strings.HasSuffix(file.Name, ".xml") {
				return scanOpenAIWebEditableXML(data, "", nil)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if !contentTypes || !relationships || !presentation {
		return openAIWebSandboxFailure("invalid_file")
	}
	return nil
}

func scanOpenAIWebEditableXML(data []byte, root string, visit func(xml.StartElement)) error {
	if len(data) == 0 || len(data) > 1<<20 {
		return openAIWebSandboxFailure("invalid_file")
	}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	depth, tokens, roots := 0, 0, 0
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return openAIWebSandboxFailure("invalid_file")
		}
		tokens++
		if tokens > 100000 {
			return openAIWebSandboxFailure("invalid_file")
		}
		switch token := token.(type) {
		case xml.StartElement:
			if depth == 0 {
				roots++
				namespaceOK := root == "Types" && token.Name.Space == "http://schemas.openxmlformats.org/package/2006/content-types" || root == "Relationships" && token.Name.Space == "http://schemas.openxmlformats.org/package/2006/relationships" || root == "presentation" && (token.Name.Space == "http://schemas.openxmlformats.org/presentationml/2006/main" || token.Name.Space == "http://purl.oclc.org/ooxml/presentationml/main")
				if roots != 1 || root != "" && (token.Name.Local != root || !namespaceOK) {
					return openAIWebSandboxFailure("invalid_file")
				}
			}
			depth++
			if depth > 64 {
				return openAIWebSandboxFailure("invalid_file")
			}
			if visit != nil {
				visit(token)
			}
		case xml.EndElement:
			depth--
		case xml.Directive:
			return openAIWebSandboxFailure("invalid_file")
		case xml.ProcInst:
			if token.Target != "xml" {
				return openAIWebSandboxFailure("invalid_file")
			}
		case xml.CharData:
			if depth == 0 && strings.TrimSpace(string(token)) != "" {
				return openAIWebSandboxFailure("invalid_file")
			}
		}
	}
	if roots != 1 || depth != 0 {
		return openAIWebSandboxFailure("invalid_file")
	}
	return nil
}

func validateOpenAIWebPPT(ctx context.Context, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(data) < 512 || !bytes.Equal(data[:8], []byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1}) || binary.LittleEndian.Uint16(data[28:30]) != 0xfffe || binary.LittleEndian.Uint16(data[32:34]) != 6 {
		return openAIWebSandboxFailure("invalid_file")
	}
	version, shift := binary.LittleEndian.Uint16(data[26:28]), binary.LittleEndian.Uint16(data[30:32])
	if version != 3 && version != 4 || version == 3 && shift != 9 || version == 4 && shift != 12 {
		return openAIWebSandboxFailure("invalid_file")
	}
	sectorSize := 1 << shift
	sectors := len(data)/sectorSize - 1
	if len(data)%sectorSize != 0 || sectors < 1 || uint64(binary.LittleEndian.Uint32(data[48:52])) >= uint64(sectors) || uint64(binary.LittleEndian.Uint32(data[44:48])) > uint64(sectors) {
		return openAIWebSandboxFailure("invalid_file")
	}
	return nil
}

func validateOpenAIWebPSD(ctx context.Context, data []byte, budget *openAIWebSandboxBudget) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(data) < 41 || string(data[:4]) != "8BPS" || binary.BigEndian.Uint16(data[4:6]) != 1 || !bytes.Equal(data[6:12], make([]byte, 6)) {
		return openAIWebSandboxFailure("invalid_file")
	}
	channels := binary.BigEndian.Uint16(data[12:14])
	height, width := binary.BigEndian.Uint32(data[14:18]), binary.BigEndian.Uint32(data[18:22])
	depth, mode := binary.BigEndian.Uint16(data[22:24]), binary.BigEndian.Uint16(data[24:26])
	if channels < 1 || channels > 56 || width < 1 || height < 1 || width > 30000 || height > 30000 || (depth != 1 && depth != 8 && depth != 16 && depth != 32) || mode > 9 || mode == 5 || mode == 6 {
		return openAIWebSandboxFailure("invalid_file")
	}
	// PSD sections are length-delimited. Check container boundaries only; the
	// delivery path neither decodes channels nor promises editable layer semantics.
	offset := 26
	for section := 0; section < 3; section++ {
		if len(data)-offset < 4 {
			return openAIWebSandboxFailure("invalid_file")
		}
		length := uint64(binary.BigEndian.Uint32(data[offset : offset+4]))
		offset += 4
		if length > uint64(len(data)-offset) {
			return openAIWebSandboxFailure("invalid_file")
		}
		offset += int(length)
	}
	if len(data)-offset < 3 || binary.BigEndian.Uint16(data[offset:offset+2]) > 3 {
		return openAIWebSandboxFailure("invalid_file")
	}
	if binary.BigEndian.Uint16(data[offset:offset+2]) == 0 {
		expected := ((uint64(width)*uint64(depth) + 7) / 8) * uint64(height) * uint64(channels)
		if expected != uint64(len(data)-offset-2) {
			return openAIWebSandboxFailure("invalid_file")
		}
	}
	return nil
}

func openAIWebEditableFileUserMessageID(payload map[string]any) string {
	messages, _ := payload["messages"].([]any)
	if len(messages) == 0 {
		return ""
	}
	message, _ := messages[len(messages)-1].(map[string]any)
	id, _ := message["id"].(string)
	return id
}
