package httputil

import (
	"errors"
	"net/http"
	"reflect"
)

// ErrFlushUnobserved means the writer performed its original Flush operation
// without exposing a result. Callers may keep streaming, but cannot use this
// result as proof that a terminal frame flushed successfully. This internal
// singleton must pass through observation wrappers unchanged. Only exact equality
// permits a compatibility mapping to nil; wrapped or joined errors remain errors.
var ErrFlushUnobserved = errors.New("response flush result is unavailable")

// FlushResponseWriter preserves explicit wrapper FlushError behavior. Only Gin's
// native adapter is bypassed because its void Flush discards the underlying error.
// Unknown wrappers retain their own Flush hooks and report an unobserved result.
func FlushResponseWriter(writer http.ResponseWriter) error {
	if flusher, ok := writer.(interface{ FlushObserved() error }); ok {
		return flusher.FlushObserved()
	}
	if flusher, ok := writer.(interface{ FlushError() error }); ok {
		return flusher.FlushError()
	}
	kind := reflect.TypeOf(writer)
	if kind != nil && kind.Kind() == reflect.Pointer {
		kind = kind.Elem()
		if kind.PkgPath() == "github.com/gin-gonic/gin" && kind.Name() == "responseWriter" {
			if header, ok := writer.(interface{ WriteHeaderNow() }); ok {
				header.WriteHeaderNow()
			}
			if wrapper, ok := writer.(interface{ Unwrap() http.ResponseWriter }); ok {
				return FlushResponseWriter(wrapper.Unwrap())
			}
		}
	}
	if flusher, ok := writer.(http.Flusher); ok {
		flusher.Flush()
		return ErrFlushUnobserved
	}
	return http.ErrNotSupported
}
