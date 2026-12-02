package service

import (
	"compress/lzw"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"time"
)

const (
	openAIImageGIFMaxBytes     = 20 << 20
	openAIImageGIFMaxFrames    = 120
	openAIImageGIFMaxPixels    = 64_000_000
	openAIImageGIFMaxDimension = 4096
	openAIImageGIFMaxTime      = 15 * time.Second
)

var openAIImageGIFValidationSlots = make(chan struct{}, 2)

type openAIImageGIFInfo struct {
	Bytes                     []byte
	Width, Height, FrameCount int
	FrameDurationsMS          []int
	DurationMS                int
	DecodedPixels             int64
}

type openAIImageGIFFrame struct {
	width, height, palette, literalWidth int
	dataStart, dataEnd                   int
}

type openAIImageGIFScanner struct {
	ctx  context.Context
	data []byte
	pos  int
}

func openAIImageGIFError(reason string) error {
	return errors.New("GIF validation failed: " + reason)
}

// validateOpenAIImageGIF runs synchronously: cancellation stops the actual work,
// not merely a caller waiting for an uninterruptible background decoder.
func validateOpenAIImageGIF(ctx context.Context, data []byte) (openAIImageGIFInfo, error) {
	var empty openAIImageGIFInfo
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if len(data) < 14 || len(data) > openAIImageGIFMaxBytes {
		return empty, openAIImageGIFError("byte budget exceeded or incomplete file")
	}
	ctx, cancel := context.WithTimeout(ctx, openAIImageGIFMaxTime)
	defer cancel()
	select {
	case openAIImageGIFValidationSlots <- struct{}{}:
		defer func() { <-openAIImageGIFValidationSlots }()
	case <-ctx.Done():
		return empty, ctx.Err()
	}
	info, frames, err := openAIImageGIFScan(ctx, data)
	if err != nil {
		return empty, err
	}
	for _, frame := range frames {
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		if err := openAIImageGIFDecodeFrame(ctx, data, frame); err != nil {
			return empty, err
		}
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	info.Bytes = data
	return info, nil
}

// The prescan validates every block and the complete animation budget before
// allocating any LZW state. Frames retain offsets into data, never pixel arrays.
func openAIImageGIFScan(ctx context.Context, data []byte) (openAIImageGIFInfo, []openAIImageGIFFrame, error) {
	var info openAIImageGIFInfo
	bad := func(reason string) (openAIImageGIFInfo, []openAIImageGIFFrame, error) {
		return openAIImageGIFInfo{}, nil, openAIImageGIFError(reason)
	}
	scanner := &openAIImageGIFScanner{ctx: ctx, data: data}
	header, err := scanner.take(13)
	if err != nil {
		return info, nil, err
	}
	if string(header[:6]) != "GIF87a" && string(header[:6]) != "GIF89a" {
		return bad("invalid header")
	}
	info.Width = int(binary.LittleEndian.Uint16(header[6:8]))
	info.Height = int(binary.LittleEndian.Uint16(header[8:10]))
	if info.Width < 1 || info.Height < 1 || info.Width > openAIImageGIFMaxDimension || info.Height > openAIImageGIFMaxDimension {
		return bad("logical dimensions exceed budget")
	}
	globalPalette := 0
	if header[10]&0x80 != 0 {
		globalPalette = 1 << (uint(header[10]&7) + 1)
		if _, err := scanner.take(3 * globalPalette); err != nil {
			return info, nil, err
		}
		// BackgroundIndex is compositor metadata tolerated by Go and browsers.
		// Actual pixel and transparency palette indexes are checked per frame.
	}
	var frames []openAIImageGIFFrame
	hasControl, transparent := false, false
	delay, transparentIndex := 0, 0
	for {
		marker, err := scanner.take(1)
		if err != nil {
			return openAIImageGIFInfo{}, nil, err
		}
		switch marker[0] {
		case 0x3b:
			if scanner.pos != len(data) || hasControl || len(frames) < 2 {
				return bad("at least two complete frames and a final trailer required")
			}
			info.FrameCount = len(frames)
			return info, frames, nil
		case 0x21:
			label, err := scanner.take(1)
			if err != nil {
				return info, nil, err
			}
			switch label[0] {
			case 0xf9:
				control, err := scanner.take(6)
				if err != nil {
					return info, nil, err
				}
				if hasControl || control[0] != 4 || control[5] != 0 || control[1]&0xe2 != 0 || (control[1]>>2)&7 > 3 {
					return bad("invalid graphic control block")
				}
				delay = int(binary.LittleEndian.Uint16(control[2:4])) * 10
				transparent, transparentIndex = control[1]&1 != 0, int(control[4])
				hasControl = true
			case 0xfe:
				if err := scanner.skipSubBlocks(); err != nil {
					return info, nil, err
				}
			case 0xff:
				application, err := scanner.take(12)
				if err != nil {
					return info, nil, err
				}
				if application[0] != 11 {
					return bad("invalid application extension")
				}
				if string(application[1:]) == "NETSCAPE2.0" || string(application[1:]) == "ANIMEXTS1.0" {
					loop, err := scanner.take(5)
					if err != nil {
						return info, nil, err
					}
					if loop[0] != 3 || loop[1] != 1 || loop[4] != 0 {
						return bad("invalid animation loop block")
					}
				} else if err := scanner.skipSubBlocks(); err != nil {
					return info, nil, err
				}
			default:
				// Plain-text rendering and undefined extension types are not
				// image frames and are outside the accepted animation format.
				return bad("unsupported extension")
			}
		case 0x2c:
			if len(frames) >= openAIImageGIFMaxFrames {
				return bad("frame budget exceeded")
			}
			// GCE is optional. Its default is zero delay and no transparency;
			// browsers may apply their own playback delay without changing metadata.
			info.DecodedPixels += int64(info.Width) * int64(info.Height)
			if info.DecodedPixels > openAIImageGIFMaxPixels {
				return bad("decoded pixel budget exceeded")
			}
			descriptor, err := scanner.take(9)
			if err != nil {
				return info, nil, err
			}
			x := int(binary.LittleEndian.Uint16(descriptor[0:2]))
			y := int(binary.LittleEndian.Uint16(descriptor[2:4]))
			frame := openAIImageGIFFrame{
				width: int(binary.LittleEndian.Uint16(descriptor[4:6])), height: int(binary.LittleEndian.Uint16(descriptor[6:8])), palette: globalPalette,
			}
			if frame.width <= 0 || frame.height <= 0 || x+frame.width > info.Width || y+frame.height > info.Height || descriptor[8]&0x18 != 0 {
				return bad("invalid frame dimensions or flags")
			}
			if descriptor[8]&0x80 != 0 {
				frame.palette = 1 << (uint(descriptor[8]&7) + 1)
				if _, err := scanner.take(3 * frame.palette); err != nil {
					return info, nil, err
				}
			}
			if frame.palette == 0 || transparent && transparentIndex >= frame.palette {
				return bad("missing palette or invalid transparent index")
			}
			literal, err := scanner.take(1)
			if err != nil {
				return info, nil, err
			}
			frame.literalWidth = int(literal[0])
			if frame.literalWidth < 2 || frame.literalWidth > 8 {
				return bad("invalid LZW literal width")
			}
			frame.dataStart = scanner.pos
			if err := scanner.skipSubBlocks(); err != nil {
				return info, nil, err
			}
			frame.dataEnd = scanner.pos
			frames = append(frames, frame)
			info.FrameDurationsMS = append(info.FrameDurationsMS, delay)
			info.DurationMS += delay
			hasControl, transparent, delay = false, false, 0
		default:
			return bad("invalid block marker")
		}
	}
}

func (scanner *openAIImageGIFScanner) take(count int) ([]byte, error) {
	if err := scanner.ctx.Err(); err != nil {
		return nil, err
	}
	if count > len(scanner.data)-scanner.pos {
		return nil, openAIImageGIFError("truncated block")
	}
	result := scanner.data[scanner.pos : scanner.pos+count]
	scanner.pos += count
	return result, nil
}

func (scanner *openAIImageGIFScanner) skipSubBlocks() error {
	for {
		size, err := scanner.take(1)
		if err != nil {
			return err
		}
		if size[0] == 0 {
			return nil
		}
		if _, err := scanner.take(int(size[0])); err != nil {
			return err
		}
	}
}

// This ByteReader avoids bufio read-ahead and checks cancellation even when a
// hostile stream emits arbitrarily many clear codes without producing pixels.
type openAIImageGIFBlocks struct {
	ctx               context.Context
	data              []byte
	pos, left, checks int
}

func (blocks *openAIImageGIFBlocks) ReadByte() (byte, error) {
	if blocks.checks&255 == 0 {
		if err := blocks.ctx.Err(); err != nil {
			return 0, err
		}
	}
	blocks.checks++
	if blocks.left == 0 {
		if blocks.pos >= len(blocks.data) {
			return 0, io.EOF
		}
		blocks.left = int(blocks.data[blocks.pos])
		blocks.pos++
		if blocks.left == 0 {
			return 0, io.EOF
		}
	}
	if blocks.pos >= len(blocks.data) {
		return 0, io.ErrUnexpectedEOF
	}
	value := blocks.data[blocks.pos]
	blocks.pos++
	blocks.left--
	return value, nil
}

func (blocks *openAIImageGIFBlocks) Read(data []byte) (int, error) {
	for i := range data {
		value, err := blocks.ReadByte()
		if err != nil {
			return i, err
		}
		data[i] = value
	}
	return len(data), nil
}

func openAIImageGIFDecodeFrame(ctx context.Context, data []byte, frame openAIImageGIFFrame) error {
	blocks := &openAIImageGIFBlocks{ctx: ctx, data: data[frame.dataStart:frame.dataEnd]}
	decoder := lzw.NewReader(blocks, lzw.LSB, frame.literalWidth)
	defer decoder.Close()
	var pixels [4096]byte
	decoded, expected := 0, frame.width*frame.height
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := decoder.Read(pixels[:])
		decoded += n
		if decoded > expected {
			return openAIImageGIFError("excess decoded frame data")
		}
		if frame.palette < 256 {
			for _, index := range pixels[:n] {
				if int(index) >= frame.palette {
					return openAIImageGIFError("pixel index outside palette")
				}
			}
		}
		if err != nil {
			if contextErr := ctx.Err(); contextErr != nil {
				return contextErr
			}
			if err != io.EOF || decoded != expected {
				return openAIImageGIFError("invalid or incomplete LZW frame")
			}
			break
		}
		if n == 0 {
			return openAIImageGIFError("LZW decoder made no progress")
		}
	}
	// Match the standard GIF decoder's compatibility allowance of one padding
	// byte after the end code, but reject arbitrary trailing compressed data.
	for padding := 0; ; padding++ {
		_, err := blocks.ReadByte()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if padding >= 1 {
			return openAIImageGIFError("trailing LZW frame data")
		}
	}
}
