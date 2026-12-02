// Adapted from narrafork-unified-gateway internal/antigravity/agcore/sse_reader.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.
// Only the independent IDE protocol dependency closure is retained.

package antigravityide

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"math"
	"strings"
)

// DefaultMaxSSEFrameBytes bounds a whole frame, including comments and field
// names, not just its data. Image responses need more than Scanner's 64 KiB.
const DefaultMaxSSEFrameBytes = 32 << 20

var ErrSSEFrameTooLarge = errors.New("antigravity SSE frame exceeds the byte limit")
var ErrSSEReadBudgetExceeded = errors.New("antigravity SSE tail exceeds the read budget")

// SSEFrame is a complete SSE event. Data joins consecutive data fields with LF.
// Feed "data: " + frame.Data to ProcessLine; do not split Data back into lines.
// Done marks an explicit [DONE] event, which must also reach the processor.
type SSEFrame struct {
	Event string
	ID    string
	Data  string
	Done  bool
}

// ProcessLine converts a complete frame to the processors' compatibility API.
func (f *SSEFrame) ProcessLine() string {
	if f == nil {
		return ""
	}
	return "data: " + f.Data
}

// SSEReader reads bounded frames, including a final frame without a blank line.
// It never uses ReadString/ReadBytes, which can allocate an unbounded line.
type SSEReader struct {
	reader                   *bufio.Reader
	source                   *io.LimitedReader
	maxBytes                 int
	remaining                int // -1 until an optional whole-tail read budget is installed
	eof                      bool
	err                      error
	preserveEmptyErrorEvents bool
}

func NewSSEReader(r io.Reader, maxFrameBytes int) *SSEReader {
	if maxFrameBytes <= 0 {
		maxFrameBytes = DefaultMaxSSEFrameBytes
	}
	source := &io.LimitedReader{R: r, N: math.MaxInt64}
	return &SSEReader{reader: bufio.NewReaderSize(source, 4096), source: source, maxBytes: maxFrameBytes, remaining: -1}
}

// NewConnectionTestSSEReader additionally exposes empty error events to the
// connection-test consumer. Other non-data events remain filtered.
func NewConnectionTestSSEReader(r io.Reader, maxFrameBytes int) *SSEReader {
	reader := NewSSEReader(r, maxFrameBytes)
	reader.preserveEmptyErrorEvents = true
	return reader
}

// LimitRemainingBytes installs a total raw byte budget for subsequent frames,
// including comments, field names and bytes already prefetched by bufio. The
// source is limited BEFORE reading/allocating a large frame. Call serially with
// ReadFrame; the budget may be narrowed but never widened.
func (r *SSEReader) LimitRemainingBytes(maxBytes int) {
	maxBytes = max(0, maxBytes)
	if r.remaining >= 0 {
		maxBytes = min(maxBytes, r.remaining)
	}
	r.remaining = maxBytes
	r.source.N = int64(max(0, maxBytes-r.reader.Buffered()))
}

// ReadFrame skips comments and non-data events, except empty error events when
// constructed for connection tests. io.EOF means the transport ended, NOT that
// generation completed: callers must check processor.TerminalSeen().
func (r *SSEReader) ReadFrame() (*SSEFrame, error) {
	if r.err != nil {
		return nil, r.err
	}
	for !r.eof {
		frame := &SSEFrame{}
		var data strings.Builder
		var line []byte
		frameBytes, dataFields := 0, 0
		for {
			if r.remaining == 0 {
				r.err = ErrSSEReadBudgetExceeded
				return nil, r.err
			}
			fragment, err := r.reader.ReadSlice('\n')
			if r.remaining >= 0 {
				if len(fragment) > r.remaining {
					r.err = ErrSSEReadBudgetExceeded
					return nil, r.err
				}
				r.remaining -= len(fragment)
				if r.remaining == 0 && errors.Is(err, io.EOF) {

					r.err = ErrSSEReadBudgetExceeded
					return nil, r.err
				}
			}
			if len(fragment) > r.maxBytes-frameBytes {
				r.err = ErrSSEFrameTooLarge
				return nil, r.err
			}
			frameBytes += len(fragment)
			line = append(line, fragment...)
			if errors.Is(err, bufio.ErrBufferFull) {
				continue
			}
			if err != nil && !errors.Is(err, io.EOF) {
				r.err = err
				return nil, err
			}
			r.eof = errors.Is(err, io.EOF)
			line = bytes.TrimSuffix(line, []byte{'\n'})
			line = bytes.TrimSuffix(line, []byte{'\r'})
			blank := len(line) == 0
			if !blank && line[0] != ':' {
				field, value, _ := bytes.Cut(line, []byte{':'})
				value = bytes.TrimPrefix(value, []byte{' '})
				switch string(field) {
				case "data":
					if dataFields > 0 {
						data.WriteByte('\n')
					}
					data.Write(value)
					dataFields++
				case "event":
					frame.Event = string(value)
				case "id":
					if !bytes.ContainsRune(value, '\x00') {
						frame.ID = string(value)
					}
				}
			}
			line = line[:0]
			if blank || r.eof {
				if dataFields > 0 || (r.preserveEmptyErrorEvents && strings.EqualFold(strings.TrimSpace(frame.Event), "error")) {
					frame.Data = data.String()
					frame.Done = strings.TrimSpace(frame.Data) == "[DONE]"
					return frame, nil
				}
				break
			}
		}
	}
	return nil, io.EOF
}
