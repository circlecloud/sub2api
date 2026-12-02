// Package jsonvalidation checks gateway JSON without changing the request bytes.
package jsonvalidation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
)

// MaxDepth counts simultaneously open JSON arrays and objects, as encoding/json
// does when decoding a whole value. Decoder.Token needs this explicit limit.
const MaxDepth = 10000

// These errors deliberately contain neither request data nor decoder diagnostics.
var (
	ErrInvalidJSON   = errors.New("invalid JSON request body")
	ErrDepthExceeded = errors.New("JSON nesting depth limit exceeded")
	ErrResourceLimit = errors.New("JSON validation memory limit exceeded")
)

const (
	memoryFixedBytes       int64 = 64 << 10
	memoryInputBytes       int64 = 8
	memoryInvalidUTF8Bytes int64 = 16
	memoryTokenBytes       int64 = 128
	memoryContainerBytes   int64 = 256
	memoryKeyBytes         int64 = 512
)

// MemoryUpperBound returns an input-length-only conservative bound for the
// validator's additional allocations, excluding the caller-owned input. Actual
// reservations are smaller: fixed + 8*n (+16*n for malformed UTF-8), 128 per
// Token call, 256 per container and a conservative 512 per object key. Each count is at
// most n, plus one final EOF call. Nothing is allocated proportional to this
// worst-case estimate, and callers should use Validate rather than reserve it.
//
// The allowance covers Go 1.27's geometrically grown decoder and traversal
// stacks, decoder buffers, decoded strings/numbers (including UTF-8 replacement)
// and allocator rounding. It bounds validator-owned
// allocations, not process RSS, GC metadata or arbitrary context implementations.
func MemoryUpperBound(bodyBytes int) (int64, error) {
	const perByte = memoryInputBytes + memoryInvalidUTF8Bytes + memoryTokenBytes + memoryContainerBytes + memoryKeyBytes
	if bodyBytes < 0 || int64(bodyBytes) > (math.MaxInt64-memoryFixedBytes-memoryTokenBytes)/perByte {
		return 0, ErrResourceLimit
	}
	return memoryFixedBytes + memoryTokenBytes + int64(bodyBytes)*perByte, nil
}

// Validate checks one complete JSON value, its depth and resource usage.
// Field conflicts belong to requestmodel.ConflictingField; JSON inside a string
// is not parsed.
// It does not retain, rewrite or reserialize the caller-owned body. Decoder
// buffers are temporary and separately budgeted. Empty input is invalid; callers
// whose protocol permits an empty body must handle that before calling Validate.
//
// ctx must carry the existing request/connection body-memory budget. The
// validator opens and releases its own nested reservation, independent of any
// already-reserved input bytes. HTTP and WebSocket use the same context API;
// deriving a context from Background would discard the caller's budget. With
// the existing budget disabled, reservation follows httputil's no-op policy.
// Budget exhaustion and cancellation are returned unchanged; JSON errors use
// the fixed, safe errors above.
func Validate(ctx context.Context, body []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := MemoryUpperBound(len(body)); err != nil {
		return err
	}
	scope, release := httputil.WithRequestBodyMemoryScope(ctx)
	defer release()
	return validate(ctx, body, func(n int64) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return httputil.ReserveRequestBodyMemory(scope, n)
	})
}

type syntaxObserverKey struct{}

// WithSyntaxObserver reports the decoder's original error and byte offset to
// internal request diagnostics while Validate keeps returning safe errors.
func WithSyntaxObserver(ctx context.Context, observe func(error, int64)) context.Context {
	return context.WithValue(ctx, syntaxObserverKey{}, observe)
}

// frame records the currently open containers and object-key budget boundaries.
type frame struct {
	object    bool
	expectKey bool
}

func validate(ctx context.Context, body []byte, reserve func(int64) error) error {
	// Reserve before even the allocation-free UTF-8 check. Decoder.Token can
	// buffer an entire string, so per-token/key charges alone are not enough.
	if err := reserve(memoryFixedBytes + int64(len(body))*memoryInputBytes); err != nil {
		return err
	}
	if !utf8.Valid(body) {
		// encoding/json replaces malformed UTF-8, potentially tripling decoded
		// strings and growing its unquote scratch. Preserve that compatibility
		// but account for its extra storage before invoking the decoder.
		if err := reserve(int64(len(body)) * memoryInvalidUTF8Bytes); err != nil {
			return err
		}
	}

	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var stack []frame
	complete := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := reserve(memoryTokenBytes); err != nil {
			return err
		}
		token, err := decoder.Token()
		if err == io.EOF {
			if complete {
				return nil
			}
			observeSyntax(ctx, decoder, io.ErrUnexpectedEOF)
			return ErrInvalidJSON
		}
		if err != nil {
			observeSyntax(ctx, decoder, err)
			// Go 1.27's jsonv2-backed Token may enforce the same depth limit
			// before returning the delimiter. Retain our independent stack
			// limit below, including for the original Token implementation.
			var syntax *json.SyntaxError
			if len(stack) == MaxDepth && errors.As(err, &syntax) && strings.Contains(syntax.Error(), "exceeded max depth") {
				return ErrDepthExceeded
			}
			return ErrInvalidJSON
		}
		if complete {
			observeSyntax(ctx, decoder, errors.New("unexpected JSON value after the first complete value"))
			return ErrInvalidJSON
		}

		if len(stack) > 0 {
			parent := &stack[len(stack)-1]
			if parent.object && parent.expectKey {
				if _, ok := token.(string); ok {
					// Retain the conservative key allowance without storing names.
					if err := reserve(memoryKeyBytes); err != nil {
						return err
					}
					parent.expectKey = false
					continue
				}
				if token != json.Delim('}') {
					return ErrInvalidJSON
				}
			} else if parent.object {
				// A container value is complete only after it is popped, but the
				// parent cannot be visited in the meantime. This also handles
				// primitive values without a recursive traversal.
				parent.expectKey = true
			}
		}

		if delim, ok := token.(json.Delim); ok {
			switch delim {
			case '{', '[':
				if len(stack) == MaxDepth {
					observeSyntax(ctx, decoder, ErrDepthExceeded)
					return ErrDepthExceeded
				}
				if err := reserve(memoryContainerBytes); err != nil {
					return err
				}
				stack = append(stack, frame{object: delim == '{', expectKey: delim == '{'})
			case '}', ']':
				if len(stack) == 0 {
					return ErrInvalidJSON
				}
				stack[len(stack)-1] = frame{}
				stack = stack[:len(stack)-1]
			}
		}
		complete = len(stack) == 0
	}
}

func observeSyntax(ctx context.Context, decoder *json.Decoder, err error) {
	if observe, _ := ctx.Value(syntaxObserverKey{}).(func(error, int64)); observe != nil {
		offset := decoder.InputOffset()
		var syntax *json.SyntaxError
		if errors.As(err, &syntax) && syntax.Offset > 0 {
			offset = syntax.Offset
		}
		observe(err, offset)
	}
}
