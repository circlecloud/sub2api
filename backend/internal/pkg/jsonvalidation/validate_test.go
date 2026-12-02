package jsonvalidation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"runtime"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
)

func TestValidate(t *testing.T) {
	tests := []struct {
		name string
		body string
		want error
	}{
		{"object", `{ "model" : "gpt", "stream":false }`, nil},
		{"array", `[{"id":1},{"id":2}]`, nil},
		{"string", `"plain"`, nil},
		{"number", `123`, nil},
		{"null", `null`, nil},
		{"bool", `true`, nil},
		{"whitespace", "\r\n\t {} \t\n", nil},
		{"case_sensitive", `{"model":"one","Model":"two"}`, nil},
		{"unicode_normalization_sensitive", `{"é":1,"e\u0301":2}`, nil},
		{"different_objects", `{"a":{"id":1},"b":{"id":2}}`, nil},
		{"string_embedded_json", `{"text":"{\"model\":1,\"model\":2}"}`, nil},
		{"schema_and_tools", `{"tools":[{"type":"function","parameters":{"type":"object","properties":{"model":{"type":"string"}}}}]}`, nil},
		{"unicode_keys", `{"模型":1,"模型二":2}`, nil},
		{"escaped_surrogate_pair", `{"\uD83D\uDE00":1,"different":2}`, nil},
		{"large_integer", `{"n":1234567890123456789012345678901234567890}`, nil},
		{"large_exponent", `{"n":1e999999999}`, nil},
		{"small_exponent", `{"n":-1e-999999999}`, nil},
		{"negative_zero", `{"n":-0.000e+999999}`, nil},
		{"duplicate_model", `{"model":"one","model":"two"}`, nil},
		{"duplicate_stream", `{"stream":true,"stream":false}`, nil},
		{"duplicate_messages", `{"messages":[],"messages":[]}`, nil},
		{"duplicate_same_value", `{"model":"same","model":"same"}`, nil},
		{"duplicate_empty_key", `{"":1,"":1}`, nil},
		{"duplicate_nested_metadata", `{"metadata":{"id":1,"id":2}}`, nil},
		{"duplicate_nested_thinking", `{"thinking":{"type":"enabled","type":"disabled"}}`, nil},
		{"duplicate_array_object", `[{"id":1,"id":2}]`, nil},
		{"duplicate_escaped_key", `{"model":1,"m\u006fdel":2}`, nil},
		{"duplicate_escaped_slash", `{"a/b":1,"a\/b":2}`, nil},
		{"duplicate_escaped_backslash", `{"a\\b":1,"a\u005cb":2}`, nil},
		{"duplicate_surrogate_pair", `{"😀":1,"\ud83d\ude00":2}`, nil},
		{"duplicate_replacement_rune", `{"�":1,"\ud800":2}`, nil},
		{"empty", ``, ErrInvalidJSON},
		{"space_only", " \t\n", ErrInvalidJSON},
		{"truncated_object", `{"x":`, ErrInvalidJSON},
		{"truncated_array", `[1`, ErrInvalidJSON},
		{"truncated_string", `"abc`, ErrInvalidJSON},
		{"truncated_keyword", `tru`, ErrInvalidJSON},
		{"invalid_escape", `{"x":"\x"}`, ErrInvalidJSON},
		{"invalid_unicode_escape", `{"x":"\u00zz"}`, ErrInvalidJSON},
		{"unescaped_control", "{\"x\":\"a\nb\"}", ErrInvalidJSON},
		{"invalid_leading_zero", `01`, ErrInvalidJSON},
		{"invalid_exponent", `1e+`, ErrInvalidJSON},
		{"missing_colon", `{"x" 1}`, ErrInvalidJSON},
		{"missing_comma", `{"x":1 "y":2}`, ErrInvalidJSON},
		{"trailing_comma_object", `{"x":1,}`, ErrInvalidJSON},
		{"trailing_comma_array", `[1,]`, ErrInvalidJSON},
		{"mismatched_container", `[{]}`, ErrInvalidJSON},
		{"unexpected_close", `}`, ErrInvalidJSON},
		{"extra_close", `[]]`, ErrInvalidJSON},
		{"second_object", `{} {}`, ErrInvalidJSON},
		{"second_number", `1 2`, ErrInvalidJSON},
		{"second_value_without_space", `truefalse`, ErrInvalidJSON},
		{"trailing_garbage", `{} not-json`, ErrInvalidJSON},
		{"trailing_top_level_comma", `{},`, ErrInvalidJSON},
		{"trailing_top_level_colon", `{}:`, ErrInvalidJSON},
		{"trailing_number_comma", `1,`, ErrInvalidJSON},
		{"trailing_bool_colon", `true:`, ErrInvalidJSON},
		{"trailing_punctuation", `[],:`, ErrInvalidJSON},
		{"bom_strict", "\xef\xbb\xbf{}", ErrInvalidJSON},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := []byte(tt.body)
			original := bytes.Clone(body)
			err := Validate(context.Background(), body)
			if !errors.Is(err, tt.want) {
				t.Fatalf("got %v, want %v", err, tt.want)
			}
			if !bytes.Equal(body, original) {
				t.Fatal("validation changed request bytes")
			}
		})
	}
}

func TestValidateCompletesSyntaxAndBudgetChecks(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want error
	}{
		{"valid", `{"a":0,"b":1}`, nil},
		{"duplicate", `{"a":0,"a":1,"tail":[0]}`, nil},
		{"escaped_duplicate", `{"a":0,"\u0061":1}`, nil},
		{"invalid_suffix", `{"a":0,"a":1,"tail":`, ErrInvalidJSON},
		{"trailing_value", `{"a":0,"a":1} {}`, ErrInvalidJSON},
		{"deep_suffix", `{"a":0,"a":1,"tail":` + strings.Repeat("[", MaxDepth) + "0" + strings.Repeat("]", MaxDepth) + `}`, ErrDepthExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(tc.body)
			original := bytes.Clone(body)
			if err := Validate(context.Background(), body); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if !bytes.Equal(body, original) {
				t.Fatal("validation changed request bytes")
			}
		})
	}
	t.Run("budget_suffix_and_release", func(t *testing.T) {
		body := []byte(`{"a":0,"a":1,"tail":[` + strings.Repeat("0,", 512) + `0]}`)
		limit := memoryFixedBytes + int64(len(body))*memoryInputBytes + 4096
		ctx, release := httputil.WithRequestBodyMemoryBudget(context.Background(), httputil.NewBodyMemoryBudget(limit))
		defer release()
		if err := Validate(ctx, body); !errors.Is(err, httputil.ErrRequestBodyMemoryBudget) {
			t.Fatalf("validation must reserve for the suffix: %v", err)
		}
		if err := httputil.ReserveRequestBodyMemory(ctx, limit); err != nil {
			t.Fatalf("validation leaked its decoder scope: %v", err)
		}
	})
	t.Run("cancellation_suffix", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		calls := 0
		err := validate(ctx, []byte(`{"a":0,"a":1,"tail":[0,1,2]}`), func(int64) error {
			calls++
			if calls == 12 {
				cancel()
			}
			return ctx.Err()
		})
		if !errors.Is(err, context.Canceled) || calls != 12 {
			t.Fatalf("validation did not honor suffix cancellation: calls=%d err=%v", calls, err)
		}
	})
}

func TestValidateDepth(t *testing.T) {
	for _, kind := range []string{"array", "object", "mixed"} {
		for _, depth := range []int{MaxDepth - 1, MaxDepth, MaxDepth + 1} {
			t.Run(fmt.Sprintf("%s_%d", kind, depth), func(t *testing.T) {
				var open, close strings.Builder
				for i := range depth {
					if kind == "object" || kind == "mixed" && i%2 == 0 {
						open.WriteString(`{"x":`)
						close.WriteByte('}')
					} else {
						open.WriteByte('[')
						close.WriteByte(']')
					}
				}
				suffix := []byte(close.String())
				for i, j := 0, len(suffix)-1; i < j; i, j = i+1, j-1 {
					suffix[i], suffix[j] = suffix[j], suffix[i]
				}
				body := []byte(open.String() + "0" + string(suffix))
				err := Validate(context.Background(), body)
				if depth > MaxDepth {
					if !errors.Is(err, ErrDepthExceeded) {
						t.Fatalf("got %v, want depth error", err)
					}
				} else if err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestValidateInvalidUTF8MatchesDecoder(t *testing.T) {
	for _, tt := range []struct {
		name string
		body []byte
		want error
	}{
		{"value", append(append([]byte(`{"x":"`), bytes.Repeat([]byte{0xff}, 1<<16)...), []byte(`"}`)...), nil},
		{"key", []byte{'{', '"', 0xff, '"', ':', '0', ',', '"', 0xfe, '"', ':', '1', '}'}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if !json.Valid(tt.body) {
				t.Fatal("fixture should follow encoding/json UTF-8 replacement semantics")
			}
			if err := Validate(context.Background(), tt.body); !errors.Is(err, tt.want) {
				t.Fatalf("got %v, want %v", err, tt.want)
			}
		})
	}
}

func TestValidateSyntaxParity(t *testing.T) {
	random := rand.New(rand.NewPCG(0x1234, 0x5678))
	alphabet := []byte("{}[],:\\\"abcdefnrtu0123456789-+.eE \r\n\t")
	for i := range 5000 {
		body := make([]byte, random.IntN(128))
		for j := range body {
			body[j] = alphabet[random.IntN(len(alphabet))]
		}
		err := Validate(context.Background(), body)
		if (err == nil) != json.Valid(body) {
			t.Fatalf("syntax mismatch at fixture %d: %q: %v", i, body, err)
		}
	}
}

func TestValidateCancelledDuringScan(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	err := validate(ctx, []byte(`{"a":[1,2,3]}`), func(n int64) error {
		calls++
		if calls == 3 {
			cancel()
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) || calls != 3 {
		t.Fatalf("scan continued after cancellation: calls=%d err=%v", calls, err)
	}
}

func TestValidateSafeErrorMessages(t *testing.T) {
	secret := strings.Repeat("private-key-content-", 4096)
	for _, body := range []string{
		`{"` + secret + `":1,"` + secret + `":2,"tail":`,
		`{"token":"` + secret,
		strings.Repeat("[", MaxDepth+1),
	} {
		err := Validate(context.Background(), []byte(body))
		if err == nil || len(err.Error()) > 80 || strings.Contains(err.Error(), "private-key-content") {
			t.Fatalf("unsafe error: %v", err)
		}
	}
}

func TestValidateMemoryBudget(t *testing.T) {
	body := []byte(`{"model":"allowed","metadata":{"a":1}}`)
	for _, tt := range []struct {
		name string
		body []byte
		want error
	}{
		{"valid", body, nil},
		{"duplicate", []byte(`{"a":1,"a":2}`), nil},
		{"syntax", []byte(`{"a":`), ErrInvalidJSON},
		{"depth", []byte(strings.Repeat("[", MaxDepth+1)), ErrDepthExceeded},
	} {
		t.Run("released_"+tt.name, func(t *testing.T) {
			const limit = 64 << 20
			budget := httputil.NewBodyMemoryBudget(limit)
			ctx, release := httputil.WithRequestBodyMemoryBudget(context.Background(), budget)
			defer release()
			if err := httputil.ReserveRequestBodyMemory(ctx, int64(len(tt.body))); err != nil {
				t.Fatal(err)
			}
			for range 3 {
				if err := Validate(ctx, tt.body); !errors.Is(err, tt.want) {
					t.Fatalf("got %v, want %v", err, tt.want)
				}
			}
			probe, releaseProbe := httputil.WithRequestBodyMemoryBudget(context.Background(), budget)
			defer releaseProbe()
			if err := httputil.ReserveRequestBodyMemory(probe, limit-int64(len(tt.body))); err != nil {
				t.Fatalf("validator leaked memory reservations: %v", err)
			}
			if err := httputil.ReserveRequestBodyMemory(probe, 1); !errors.Is(err, httputil.ErrRequestBodyMemoryBudget) {
				t.Fatalf("validator released original body reservation: %v", err)
			}
		})
	}
	t.Run("insufficient_before_scan", func(t *testing.T) {
		ctx, release := httputil.WithRequestBodyMemoryBudget(context.Background(), httputil.NewBodyMemoryBudget(1))
		defer release()
		if err := Validate(ctx, []byte(`{"a":1,"a":2}`)); !errors.Is(err, httputil.ErrRequestBodyMemoryBudget) {
			t.Fatalf("budget must be checked before decoding: %v", err)
		}
	})
	t.Run("closed_scope", func(t *testing.T) {
		ctx, release := httputil.WithRequestBodyMemoryBudget(context.Background(), httputil.NewBodyMemoryBudget(1<<20))
		release()
		if err := Validate(ctx, body); !errors.Is(err, httputil.ErrRequestBodyMemoryBudget) {
			t.Fatalf("closed request accepted validation: %v", err)
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := Validate(ctx, body); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled request accepted validation: %v", err)
		}
	})
	t.Run("disabled", func(t *testing.T) {
		ctx, release := httputil.WithRequestBodyMemoryBudget(context.Background(), httputil.NewBodyMemoryBudget(0))
		defer release()
		if err := Validate(ctx, body); err != nil {
			t.Fatal(err)
		}
	})
}

func TestMemoryUpperBound(t *testing.T) {
	for _, n := range []int{0, 1, 1024, 64 << 20} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			bound, err := MemoryUpperBound(n)
			if err != nil || bound <= int64(n) {
				t.Fatalf("invalid conservative bound: %d %v", bound, err)
			}
		})
	}
	for _, n := range []int{-1, math.MaxInt} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			if _, err := MemoryUpperBound(n); !errors.Is(err, ErrResourceLimit) {
				t.Fatalf("unsafe estimate accepted: %v", err)
			}
		})
	}
}

func TestValidateEveryReservationFailure(t *testing.T) {
	for name, body := range map[string][]byte{
		"containers_and_keys": []byte(`{"a":[{"b":"x"},{"c":"y"}],"d":true}`),
		"invalid_utf8":        {'"', 0xff, '"'},
	} {
		var charges []int64
		if err := validate(context.Background(), body, func(n int64) error {
			charges = append(charges, n)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		var before int64
		for i, charge := range charges {
			t.Run(fmt.Sprintf("%s_%d", name, i), func(t *testing.T) {
				limit := before + charge - 1
				budget := httputil.NewBodyMemoryBudget(limit)
				ctx, release := httputil.WithRequestBodyMemoryBudget(context.Background(), budget)
				defer release()
				if err := Validate(ctx, body); !errors.Is(err, httputil.ErrRequestBodyMemoryBudget) {
					t.Fatalf("reservation %d was bypassed: %v", i, err)
				}
				probe, releaseProbe := httputil.WithRequestBodyMemoryBudget(context.Background(), budget)
				defer releaseProbe()
				if err := httputil.ReserveRequestBodyMemory(probe, limit); err != nil {
					t.Fatalf("reservation %d leaked on failure: %v", i, err)
				}
			})
			before += charge
		}
	}
}

func TestValidateAllocationsCovered(t *testing.T) {
	for name, body := range validationBenchmarkBodies() {
		t.Run(name, func(t *testing.T) {
			// Warm standard-library caches separately from this invocation's
			// owned allocations. TotalAlloc also counts garbage not reclaimed
			// yet; this is stricter than checking only live heap growth.
			_ = Validate(context.Background(), body)
			runtime.GC()
			var before, after runtime.MemStats
			var reserved int64
			runtime.ReadMemStats(&before)
			err := validate(context.Background(), body, func(n int64) error {
				reserved += n
				return nil
			})
			runtime.ReadMemStats(&after)
			if err != nil {
				t.Fatal(err)
			}
			bound, boundErr := MemoryUpperBound(len(body))
			allocated := after.TotalAlloc - before.TotalAlloc
			t.Logf("input=%d allocated=%d reserved=%d worst_case=%d", len(body), allocated, reserved, bound)
			if boundErr != nil || reserved > bound || allocated > uint64(reserved) {
				t.Fatalf("allocation allowance is insufficient: allocated=%d reserved=%d bound=%d err=%v", allocated, reserved, bound, boundErr)
			}
		})
	}
}

func TestValidateLargeBodyWithAdditionalBudget(t *testing.T) {
	body := []byte(`{"image":"` + strings.Repeat("A", 4<<20) + `"}`)
	t.Run("input_reservation_does_not_cover_validation", func(t *testing.T) {
		ctx, release := httputil.WithRequestBodyMemoryBudget(context.Background(), httputil.NewBodyMemoryBudget(int64(len(body))))
		defer release()
		if err := httputil.ReserveRequestBodyMemory(ctx, int64(len(body))); err != nil {
			t.Fatal(err)
		}
		if err := Validate(ctx, body); !errors.Is(err, httputil.ErrRequestBodyMemoryBudget) {
			t.Fatalf("validator relied on original body reservation: %v", err)
		}
	})
	t.Run("separate_additional_budget", func(t *testing.T) {
		ctx, release := httputil.WithRequestBodyMemoryBudget(context.Background(), httputil.NewBodyMemoryBudget(40<<20))
		defer release()
		if err := httputil.ReserveRequestBodyMemory(ctx, int64(len(body))); err != nil {
			t.Fatal(err)
		}
		if err := Validate(ctx, body); err != nil {
			t.Fatal(err)
		}
	})
}

func validationBenchmarkBodies() map[string][]byte {
	var smallKeys strings.Builder
	smallKeys.WriteByte('{')
	for i := range 10000 {
		if i > 0 {
			smallKeys.WriteByte(',')
		}
		fmt.Fprintf(&smallKeys, `"k%d":0`, i)
	}
	smallKeys.WriteByte('}')
	longKey := strings.Repeat("k", 1<<20)
	return map[string][]byte{
		"small":                   []byte(`{"model":"gpt","messages":[{"role":"user","content":"hello"}]}`),
		"base64_1MiB":             []byte(`{"image":"` + strings.Repeat("A", 1<<20) + `"}`),
		"many_small_keys":         []byte(smallKeys.String()),
		"duplicate_small_key":     []byte(strings.TrimSuffix(smallKeys.String(), "}") + `,"k0":0}`),
		"repeated_small_keys":     []byte(`{` + strings.Repeat(`"x":0,`, 10000) + `"x":0}`),
		"large_number_64KiB":      []byte(`{"n":` + strings.Repeat("9", 1<<16) + `}`),
		"long_key_1MiB":           []byte(`{"` + longKey + `":0}`),
		"duplicate_long_key_1MiB": []byte(`{"` + longKey + `":0,"` + longKey + `":1}`),
		"depth_10000":             []byte(strings.Repeat("[", MaxDepth) + "0" + strings.Repeat("]", MaxDepth)),
		"escaped_1MiB":            []byte(`{"x":"` + strings.Repeat(`\u0061`, (1<<20)/6) + `"}`),
		"invalid_utf8_64KiB":      append(append([]byte(`{"x":"`), bytes.Repeat([]byte{0xff}, 1<<16)...), []byte(`"}`)...),
	}
}

func BenchmarkValidate(b *testing.B) {
	for name, body := range validationBenchmarkBodies() {
		b.Run(name, func(b *testing.B) {
			budget := httputil.NewBodyMemoryBudget(256 << 20)
			ctx, release := httputil.WithRequestBodyMemoryBudget(context.Background(), budget)
			defer release()
			b.SetBytes(int64(len(body)))
			b.ReportAllocs()
			for b.Loop() {
				err := Validate(ctx, body)
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
