package lmdetector

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// ImportZIP accepts a complete, root-level bundle.json + shared_detector.bin.
// unified_bank.json and source.json are optional. Any provided bank is checked
// against the bundle; the SDK bank is always derived from the original manifest.
func (m *Manager) ImportZIP(ctx context.Context, reader io.ReaderAt, size int64) (*Snapshot, error) {
	m.update.Lock()
	defer m.update.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if reader == nil || size <= 0 || size > m.limits.ArchiveBytes {
		return nil, errors.New("invalid reference archive size")
	}
	if err := validateZIPDirectory(ctx, reader, size); err != nil {
		return nil, err
	}
	archive, err := zip.NewReader(reader, size)
	if err != nil {
		return nil, fmt.Errorf("open reference ZIP: %w", err)
	}
	if len(archive.File) < 2 || len(archive.File) > 4 {
		return nil, errors.New("reference ZIP must contain two to four bundle files")
	}
	files := make(map[string]*zip.File, len(archive.File))
	var total uint64
	for _, file := range archive.File {
		if !safeRelative(file.Name) || strings.Contains(file.Name, "/") || !file.Mode().IsRegular() || files[file.Name] != nil || file.Flags&1 != 0 {
			return nil, errors.New("invalid, duplicate, or encrypted ZIP entry")
		}
		limit := m.limits.ManifestBytes
		switch file.Name {
		case detectorFile:
			limit = m.limits.DetectorBytes
		case manifestFile, bankFile, sourceFile:
		default:
			return nil, errors.New("unexpected reference ZIP entry")
		}
		if file.UncompressedSize64 > uint64(limit) {
			return nil, errors.New("reference ZIP entry exceeds size limit")
		}
		total += file.UncompressedSize64
		if total > uint64(m.limits.DetectorBytes+3*m.limits.ManifestBytes) {
			return nil, errors.New("reference ZIP exceeds expanded size limit")
		}
		files[file.Name] = file
	}
	if files[manifestFile] == nil || files[detectorFile] == nil {
		return nil, errors.New("reference ZIP requires bundle.json and shared_detector.bin")
	}
	manifest, err := readZIPFile(ctx, files[manifestFile], m.limits.ManifestBytes)
	if err != nil {
		return nil, err
	}
	bundle, err := parseBundle(manifest, m.limits)
	if err != nil {
		return nil, err
	}
	if bank := files[bankFile]; bank != nil {
		data, err := readZIPFile(ctx, bank, m.limits.ManifestBytes)
		if err != nil {
			return nil, err
		}
		if err := validateBank(data, bundle); err != nil {
			return nil, err
		}
	}
	source := "zip-import"
	if file := files[sourceFile]; file != nil {
		data, err := readZIPFile(ctx, file, m.limits.ManifestBytes)
		if err != nil {
			return nil, err
		}
		if err := rejectDuplicateKeys(data); err != nil {
			return nil, err
		}
		var provenance struct {
			Source string `json:"source"`
		}
		if err := json.Unmarshal(data, &provenance); err != nil {
			return nil, err
		}
		if provenance.Source != "" {
			// This is user-supplied provenance, never a URL used for requests.
			if len(provenance.Source) > 2048 || strings.ContainsAny(provenance.Source, "\r\n\x00") {
				return nil, errors.New("invalid imported reference source")
			}
			source += ":" + provenance.Source
		}
	}
	stage, err := os.MkdirTemp(m.root, ".import-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	binary, err := files[detectorFile].Open()
	if err != nil {
		return nil, err
	}
	err = m.writeDetector(ctx, stage, binary, bundle.Files[detectorFile].SHA256)
	binary.Close()
	if err != nil {
		return nil, err
	}
	return m.install(ctx, stage, bundle, manifest, source)
}

// Bound the central directory before archive/zip allocates one File per entry.
// Bundle archives fit comfortably in ordinary ZIP; split and ZIP64 containers
// are unnecessary at the configured size limits.
func validateZIPDirectory(ctx context.Context, reader io.ReaderAt, size int64) error {
	invalid := errors.New("invalid or oversized reference ZIP directory")
	if size < 22 {
		return invalid
	}
	tailOffset := max(int64(0), size-(22+65535))
	tail, err := readBounded(contextReader{ctx: ctx, reader: io.NewSectionReader(reader, tailOffset, size-tailOffset)}, 22+65535)
	if err != nil {
		return err
	}
	var end []byte
	var endOffset int64
	for index := len(tail) - 22; index >= 0; index-- {
		if bytes.Equal(tail[index:index+4], []byte{'P', 'K', 5, 6}) && index+22+int(binary.LittleEndian.Uint16(tail[index+20:index+22])) == len(tail) {
			end, endOffset = tail[index:index+22], tailOffset+int64(index)
			break
		}
	}
	if end == nil || binary.LittleEndian.Uint16(end[4:6]) != 0 || binary.LittleEndian.Uint16(end[6:8]) != 0 {
		return invalid
	}
	count := int(binary.LittleEndian.Uint16(end[10:12]))
	directorySize := int64(binary.LittleEndian.Uint32(end[12:16]))
	directoryOffset := int64(binary.LittleEndian.Uint32(end[16:20]))
	if count < 2 || count > 4 || int(binary.LittleEndian.Uint16(end[8:10])) != count || directorySize > 1<<20 || directoryOffset+directorySize != endOffset {
		return invalid
	}
	directory, err := readBounded(contextReader{ctx: ctx, reader: io.NewSectionReader(reader, directoryOffset, directorySize)}, 1<<20)
	if err != nil {
		return err
	}
	parsed := 0
	for len(directory) > 0 {
		if len(directory) < 46 || !bytes.Equal(directory[:4], []byte{'P', 'K', 1, 2}) || parsed >= count {
			return invalid
		}
		entrySize := 46 + int(binary.LittleEndian.Uint16(directory[28:30])) + int(binary.LittleEndian.Uint16(directory[30:32])) + int(binary.LittleEndian.Uint16(directory[32:34]))
		if entrySize > len(directory) {
			return invalid
		}
		directory, parsed = directory[entrySize:], parsed+1
	}
	if parsed != count {
		return invalid
	}
	return nil
}

func readZIPFile(ctx context.Context, file *zip.File, limit int64) ([]byte, error) {
	reader, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	return readBounded(contextReader{ctx: ctx, reader: reader}, limit)
}
