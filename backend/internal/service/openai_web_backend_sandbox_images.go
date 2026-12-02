package service

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"path"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

type openAIWebSandboxImage struct {
	Data             []byte
	Filename         string
	MIMEType         string
	Width            int
	Height           int
	FrameCount       int
	FrameDurationsMS []int
}

func openAIWebSandboxImageSuffix(filename string) bool {
	switch strings.ToLower(path.Ext(filename)) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp", ".tif", ".tiff":
		return true
	default:
		return false
	}
}

func validateOpenAIWebSandboxImage(ctx context.Context, data []byte, filename string) (openAIWebSandboxImage, error) {
	if err := ctx.Err(); err != nil {
		return openAIWebSandboxImage{}, err
	}
	if len(data) == 0 || int64(len(data)) > openAIImageMaxDownloadBytes {
		return openAIWebSandboxImage{}, openAIWebSandboxFailure("entry_limit")
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width <= 0 || config.Height <= 0 {
		return openAIWebSandboxImage{}, openAIWebSandboxFailure("invalid_image")
	}
	if int64(config.Width) > 40_000_000/int64(config.Height) {
		return openAIWebSandboxImage{}, openAIWebSandboxFailure("pixel_limit")
	}
	mimeType, extension := "", ""
	switch format {
	case "png":
		mimeType, extension = "image/png", ".png"
	case "jpeg":
		mimeType, extension = "image/jpeg", ".jpg"
	case "webp":
		mimeType, extension = "image/webp", ".webp"
	case "gif":
		mimeType, extension = "image/gif", ".gif"
	case "bmp":
		mimeType, extension = "image/bmp", ".bmp"
	case "tiff":
		mimeType, extension = "image/tiff", ".tiff"
	default:
		return openAIWebSandboxImage{}, openAIWebSandboxFailure("invalid_image")
	}
	frameCount := 0
	var frameDurationsMS []int
	if format == "gif" {
		// Animation rules have one implementation, shared with the GIF pathway.
		info, err := validateOpenAIImageGIF(ctx, data)
		if err != nil {
			return openAIWebSandboxImage{}, err
		}
		if info.Width != config.Width || info.Height != config.Height {
			return openAIWebSandboxImage{}, openAIWebSandboxFailure("invalid_image")
		}
		frameCount, frameDurationsMS = info.FrameCount, append([]int(nil), info.FrameDurationsMS...)
	} else {
		decoded, actualFormat, err := image.Decode(&openAIWebSandboxContextReader{ctx: ctx, reader: bytes.NewReader(data)})
		if err != nil {
			if ctx.Err() != nil {
				return openAIWebSandboxImage{}, ctx.Err()
			}
			return openAIWebSandboxImage{}, openAIWebSandboxFailure("invalid_image")
		}
		if actualFormat != format || decoded.Bounds().Dx() != config.Width || decoded.Bounds().Dy() != config.Height {
			return openAIWebSandboxImage{}, openAIWebSandboxFailure("invalid_image")
		}
	}
	if err := ctx.Err(); err != nil {
		return openAIWebSandboxImage{}, err
	}
	name := path.Base(filename)
	name = strings.TrimSuffix(name, path.Ext(name)) + extension
	return openAIWebSandboxImage{Data: data, Filename: name, MIMEType: mimeType, Width: config.Width, Height: config.Height, FrameCount: frameCount, FrameDurationsMS: frameDurationsMS}, nil
}

type openAIWebSandboxContextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *openAIWebSandboxContextReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(buffer)
}

func (b *openAIWebSandboxBudget) verifyImage(data []byte, filename string) (openAIWebSandboxImage, error) {
	if err := b.check(); err != nil {
		return openAIWebSandboxImage{}, err
	}
	if b.Images >= b.Limits.Images {
		return openAIWebSandboxImage{}, openAIWebSandboxFailure("image_limit")
	}
	// Budget checks precede allocating a full decoded bitmap.
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width <= 0 || config.Height <= 0 {
		return openAIWebSandboxImage{}, openAIWebSandboxFailure("invalid_image")
	}
	if int64(config.Width) > b.Limits.Pixels/int64(config.Height) || int64(config.Width) > (b.Limits.TotalPixels-b.Pixels)/int64(config.Height) {
		return openAIWebSandboxImage{}, openAIWebSandboxFailure("pixel_limit")
	}
	result, err := validateOpenAIWebSandboxImage(b.ctx, data, filename)
	if err != nil {
		return openAIWebSandboxImage{}, err
	}
	if result.Width != config.Width || result.Height != config.Height || len(result.Data) == 0 {
		return openAIWebSandboxImage{}, openAIWebSandboxFailure("invalid_image")
	}
	if err := b.check(); err != nil {
		return openAIWebSandboxImage{}, err
	}
	b.Images++
	b.Pixels += int64(config.Width) * int64(config.Height)
	return result, nil
}

func openAIWebSandboxSafeArchiveName(name string, directory bool) bool {
	if name == "" || !utf8.ValidString(name) || len(name) > openAIWebSandboxMaxPathBytes || strings.HasPrefix(name, "/") || strings.ContainsAny(name, "\\:?#") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return false
	}
	if directory {
		name = strings.TrimSuffix(name, "/")
	}
	for _, segment := range strings.Split(name, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}
	// ZIP member names are not URLs. Encoded traversal is also rejected to
	// prevent a later consumer from interpreting the package differently.
	if strings.Contains(name, "%") {
		return false
	}
	return true
}

func openAIWebSandboxArchiveExtraSafe(extra []byte) bool {
	for len(extra) > 0 {
		if len(extra) < 4 {
			return false
		}
		kind, size := binary.LittleEndian.Uint16(extra[:2]), int(binary.LittleEndian.Uint16(extra[2:4]))
		extra = extra[4:]
		if size > len(extra) {
			return false
		}
		// PKWARE/ASi Unix link targets must not hide in a regular-file entry.
		if kind == 0x000d && size > 12 || kind == 0x756e && size > 14 {
			return false
		}
		extra = extra[size:]
	}
	return true
}

func validateOpenAIWebSandboxLocalZIPHeader(payload []byte, file *zip.File, start uint64) error {
	offset, err := file.DataOffset()
	if err != nil || offset < 30 || offset > int64(len(payload)) || start > uint64(offset)-30 || !bytes.Equal(payload[start:start+4], []byte("PK\x03\x04")) {
		return openAIWebSandboxFailure("invalid_archive")
	}
	header := payload[start : start+30]
	nameLength, extraLength := uint64(binary.LittleEndian.Uint16(header[26:28])), uint64(binary.LittleEndian.Uint16(header[28:30]))
	if start+30+nameLength+extraLength != uint64(offset) || string(payload[start+30:start+30+nameLength]) != file.Name {
		return openAIWebSandboxFailure("invalid_archive")
	}
	flags := binary.LittleEndian.Uint16(header[6:8])
	if flags&1 != 0 || flags&(1<<6) != 0 || flags&(1<<13) != 0 {
		return openAIWebSandboxFailure("encrypted_archive")
	}
	if flags != file.Flags || binary.LittleEndian.Uint16(header[8:10]) != file.Method {
		return openAIWebSandboxFailure("invalid_archive")
	}
	if !openAIWebSandboxArchiveExtraSafe(payload[start+30+nameLength : offset]) {
		return openAIWebSandboxFailure("unsafe_archive")
	}
	if flags&8 == 0 {
		compressed, expanded := uint64(binary.LittleEndian.Uint32(header[18:22])), uint64(binary.LittleEndian.Uint32(header[22:26]))
		if compressed == 0xffffffff || expanded == 0xffffffff {
			extra := payload[start+30+nameLength : offset]
			found := false
			for len(extra) >= 4 {
				kind, size := binary.LittleEndian.Uint16(extra[:2]), int(binary.LittleEndian.Uint16(extra[2:4]))
				data := extra[4 : 4+size]
				extra = extra[4+size:]
				if kind != 1 {
					continue
				}
				if expanded == 0xffffffff {
					if len(data) < 8 {
						return openAIWebSandboxFailure("invalid_archive")
					}
					expanded = binary.LittleEndian.Uint64(data[:8])
					data = data[8:]
				}
				if compressed == 0xffffffff {
					if len(data) < 8 {
						return openAIWebSandboxFailure("invalid_archive")
					}
					compressed = binary.LittleEndian.Uint64(data[:8])
				}
				found = true
				break
			}
			if !found {
				return openAIWebSandboxFailure("invalid_archive")
			}
		}
		if binary.LittleEndian.Uint32(header[14:18]) != file.CRC32 || compressed != file.CompressedSize64 || expanded != file.UncompressedSize64 {
			return openAIWebSandboxFailure("invalid_archive")
		}
	}
	return nil
}

// Bound the central directory before archive/zip allocates a File per entry.
// ZIP64 uses the same small budgets; multi-disk packages are rejected.
func preflightOpenAIWebSandboxZIP(payload []byte, remainingEntries int, localOffsets map[string]uint64) error {
	for end := len(payload) - 22; end >= max(0, len(payload)-22-65535); end-- {
		if !bytes.Equal(payload[end:end+4], []byte("PK\x05\x06")) {
			continue
		}
		header := payload[end : end+22]
		if end+22+int(binary.LittleEndian.Uint16(header[20:22])) != len(payload) {
			continue
		}
		entries := int(binary.LittleEndian.Uint16(header[10:12]))
		if binary.LittleEndian.Uint16(header[4:6]) != 0 || binary.LittleEndian.Uint16(header[6:8]) != 0 || int(binary.LittleEndian.Uint16(header[8:10])) != entries {
			return openAIWebSandboxFailure("invalid_archive")
		}
		size, offset := uint64(binary.LittleEndian.Uint32(header[12:16])), uint64(binary.LittleEndian.Uint32(header[16:20]))
		directoryEnd := uint64(end)
		if end >= 20 && bytes.Equal(payload[end-20:end-16], []byte("PK\x06\x07")) {
			locator := payload[end-20 : end]
			if binary.LittleEndian.Uint32(locator[4:8]) != 0 || binary.LittleEndian.Uint32(locator[16:20]) != 1 {
				return openAIWebSandboxFailure("invalid_archive")
			}
			recordOffset := binary.LittleEndian.Uint64(locator[8:16])
			if recordOffset > uint64(end-20) || uint64(end-20)-recordOffset < 56 || !bytes.Equal(payload[recordOffset:recordOffset+4], []byte("PK\x06\x06")) {
				return openAIWebSandboxFailure("invalid_archive")
			}
			record := payload[recordOffset : recordOffset+56]
			if binary.LittleEndian.Uint64(record[4:12]) != uint64(end-20)-recordOffset-12 || binary.LittleEndian.Uint32(record[16:20]) != 0 || binary.LittleEndian.Uint32(record[20:24]) != 0 || binary.LittleEndian.Uint64(record[24:32]) != binary.LittleEndian.Uint64(record[32:40]) {
				return openAIWebSandboxFailure("invalid_archive")
			}
			count := binary.LittleEndian.Uint64(record[32:40])
			if count > uint64(max(0, remainingEntries)) {
				return openAIWebSandboxFailure("entry_count_limit")
			}
			if entries != 65535 && uint64(entries) != count || size != 0xffffffff && size != binary.LittleEndian.Uint64(record[40:48]) || offset != 0xffffffff && offset != binary.LittleEndian.Uint64(record[48:56]) {
				return openAIWebSandboxFailure("invalid_archive")
			}
			entries, size, offset, directoryEnd = int(count), binary.LittleEndian.Uint64(record[40:48]), binary.LittleEndian.Uint64(record[48:56]), recordOffset
		}
		if entries > remainingEntries {
			return openAIWebSandboxFailure("entry_count_limit")
		}
		if offset > directoryEnd || size != directoryEnd-offset {
			return openAIWebSandboxFailure("invalid_archive")
		}
		cursor := offset
		for entry := 0; entry < entries; entry++ {
			if cursor+46 > directoryEnd || !bytes.Equal(payload[cursor:cursor+4], []byte("PK\x01\x02")) {
				return openAIWebSandboxFailure("invalid_archive")
			}
			record := payload[cursor : cursor+46]
			if binary.LittleEndian.Uint16(record[34:36]) != 0 || binary.LittleEndian.Uint32(record[42:46]) != 0xffffffff && uint64(binary.LittleEndian.Uint32(record[42:46])) >= offset {
				return openAIWebSandboxFailure("invalid_archive")
			}
			nameLength, extraLength := uint64(binary.LittleEndian.Uint16(record[28:30])), uint64(binary.LittleEndian.Uint16(record[30:32]))
			next := cursor + 46 + nameLength + extraLength + uint64(binary.LittleEndian.Uint16(record[32:34]))
			if next > directoryEnd {
				return openAIWebSandboxFailure("invalid_archive")
			}
			name := string(payload[cursor+46 : cursor+46+nameLength])
			if _, duplicate := localOffsets[name]; duplicate {
				return openAIWebSandboxFailure("unsafe_archive")
			}
			localOffset := uint64(binary.LittleEndian.Uint32(record[42:46]))
			if localOffset == 0xffffffff {
				extra := payload[cursor+46+nameLength : cursor+46+nameLength+extraLength]
				if !openAIWebSandboxArchiveExtraSafe(extra) {
					return openAIWebSandboxFailure("unsafe_archive")
				}
				found := false
				for len(extra) >= 4 {
					kind, size := binary.LittleEndian.Uint16(extra[:2]), int(binary.LittleEndian.Uint16(extra[2:4]))
					data := extra[4 : 4+size]
					extra = extra[4+size:]
					if kind != 1 {
						continue
					}
					if binary.LittleEndian.Uint32(record[24:28]) == 0xffffffff {
						if len(data) < 8 {
							return openAIWebSandboxFailure("invalid_archive")
						}
						data = data[8:]
					}
					if binary.LittleEndian.Uint32(record[20:24]) == 0xffffffff {
						if len(data) < 8 {
							return openAIWebSandboxFailure("invalid_archive")
						}
						data = data[8:]
					}
					if len(data) < 8 {
						return openAIWebSandboxFailure("invalid_archive")
					}
					localOffset, found = binary.LittleEndian.Uint64(data[:8]), true
					break
				}
				if !found {
					return openAIWebSandboxFailure("invalid_archive")
				}
			}
			if localOffset >= offset {
				return openAIWebSandboxFailure("invalid_archive")
			}
			localOffsets[name] = localOffset
			cursor = next
		}
		if cursor != directoryEnd {
			return openAIWebSandboxFailure("invalid_archive")
		}
		return nil
	}
	return openAIWebSandboxFailure("invalid_archive")
}

// Every entry is read, including ignored non-images, so CRC errors, forged
// lengths and expansion limits cannot hide behind a benign first image.
func (b *openAIWebSandboxBudget) archiveEntries(payload []byte, visit func(*zip.File, []byte) error) error {
	if err := b.check(); err != nil {
		return err
	}
	localOffsets := make(map[string]uint64)
	if err := preflightOpenAIWebSandboxZIP(payload, b.Limits.Entries-b.Entries, localOffsets); err != nil {
		return err
	}
	reader, err := zip.NewReader(bytes.NewReader(payload), int64(len(payload)))
	if err != nil {
		return openAIWebSandboxFailure("invalid_archive")
	}
	if len(reader.File) == 0 {
		return openAIWebSandboxFailure("empty_archive")
	}
	if len(reader.File) > b.Limits.Entries-b.Entries {
		return openAIWebSandboxFailure("entry_count_limit")
	}
	entries := append([]*zip.File(nil), reader.File...)
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	seen := make(map[string]bool)
	for _, file := range entries {
		if err := b.check(); err != nil {
			return err
		}
		b.Entries++
		if file.Flags&1 != 0 || file.Flags&(1<<6) != 0 || file.Flags&(1<<13) != 0 {
			return openAIWebSandboxFailure("encrypted_archive")
		}
		if !openAIWebSandboxArchiveExtraSafe(file.Extra) || file.ExternalAttrs&0x400 != 0 {
			return openAIWebSandboxFailure("unsafe_archive")
		}
		if err := validateOpenAIWebSandboxLocalZIPHeader(payload, file, localOffsets[file.Name]); err != nil {
			return err
		}
		mode := file.Mode()
		directory := mode.IsDir()
		if !openAIWebSandboxSafeArchiveName(file.Name, directory) || (!directory && !mode.IsRegular()) || seen[file.Name] {
			return openAIWebSandboxFailure("unsafe_archive")
		}
		seen[file.Name] = true
		if file.Method != zip.Store && file.Method != zip.Deflate {
			return openAIWebSandboxFailure("unsafe_archive")
		}
		if file.UncompressedSize64 > uint64(b.Limits.EntryBytes) {
			return openAIWebSandboxFailure("entry_limit")
		}
		remainingExpanded := b.Limits.ExpandedBytes - b.Expanded
		if remainingExpanded < 0 || file.UncompressedSize64 > uint64(remainingExpanded) {
			return openAIWebSandboxFailure("expanded_limit")
		}
		stream, err := file.Open()
		if err != nil {
			return openAIWebSandboxFailure("invalid_archive")
		}
		limit := min(b.Limits.EntryBytes, b.Limits.ExpandedBytes-b.Expanded)
		data, readErr := readOpenAIWebSandboxBounded(b, stream, limit, false)
		_ = stream.Close()
		b.Expanded += int64(len(data))
		if readErr != nil {
			if b.ctx.Err() != nil {
				return b.ctx.Err()
			}
			if failure, ok := readErr.(*openAIWebSandboxError); ok && failure.Reason == "download_limit" {
				if limit == b.Limits.EntryBytes {
					return openAIWebSandboxFailure("entry_limit")
				}
				return openAIWebSandboxFailure("expanded_limit")
			}
			return openAIWebSandboxFailure("invalid_archive")
		}
		if uint64(len(data)) != file.UncompressedSize64 {
			return openAIWebSandboxFailure("invalid_archive")
		}
		if directory {
			if len(data) != 0 {
				return openAIWebSandboxFailure("unsafe_archive")
			}
			continue
		}
		if visit != nil {
			if err := visit(file, data); err != nil {
				return err
			}
		}
	}
	return b.check()
}

func (b *openAIWebSandboxBudget) UnpackImages(payload []byte, filename string) ([]openAIWebSandboxImage, error) {
	if strings.EqualFold(path.Ext(filename), ".zip") {
		var images []openAIWebSandboxImage
		err := b.archiveEntries(payload, func(file *zip.File, data []byte) error {
			if !openAIWebSandboxImageSuffix(file.Name) {
				return nil
			}
			image, err := b.verifyImage(data, file.Name)
			if err != nil {
				return err
			}
			images = append(images, image)
			return nil
		})
		// ZIP output is atomic: never expose any items from a rejected package.
		if err != nil {
			return nil, err
		}
		if len(images) == 0 {
			return nil, openAIWebSandboxFailure("no_images")
		}
		return images, nil
	}
	if !openAIWebSandboxImageSuffix(filename) {
		return nil, openAIWebSandboxFailure("invalid_reference")
	}
	image, err := b.verifyImage(payload, filename)
	if err != nil {
		return nil, err
	}
	return []openAIWebSandboxImage{image}, nil
}

// Successful independent images are preserved on a later failure. An invalid
// ZIP contributes no partial items; callers receive the real error alongside
// any previously verified results and must not issue another generation POST.
// Completion is checked after a fully validated image or atomic archive batch.
func (d *openAIWebSandboxDownloader) downloadImagesUntil(references []openAIWebSandboxReference, complete func([]openAIWebSandboxImage) bool) ([]openAIWebSandboxImage, error) {
	if len(references) > d.budget.Limits.Entries {
		return nil, openAIWebSandboxFailure("entry_count_limit")
	}
	var result []openAIWebSandboxImage
	var unique []openAIWebSandboxReference
	positions := make(map[string]int)
	for _, reference := range references {
		key := reference.ConversationID + "\x00" + reference.Path
		if index, exists := positions[key]; exists {
			unique[index] = reference
		} else {
			positions[key] = len(unique)
			unique = append(unique, reference)
		}
	}
	for _, reference := range unique {
		if err := d.budget.check(); err != nil {
			return result, err
		}
		if !openAIWebSandboxImageSuffix(reference.Path) && !strings.EqualFold(path.Ext(reference.Path), ".zip") {
			continue
		}
		limit := d.budget.Limits.DownloadBytes
		if !strings.EqualFold(path.Ext(reference.Path), ".zip") {
			limit = min(limit, openAIImageMaxDownloadBytes)
		}
		payload, err := d.Download(reference, limit)
		if err != nil {
			return result, err
		}
		images, err := d.budget.UnpackImages(payload, reference.Path)
		if err != nil {
			return result, err
		}
		result = append(result, images...)
		if complete != nil && complete(images) {
			return result, d.budget.check()
		}
	}
	if len(result) == 0 {
		return nil, openAIWebSandboxFailure("no_images")
	}
	return result, nil
}
