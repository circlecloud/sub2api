package kiro

import (
	"errors"
	"fmt"
)

var (
	ErrAllEndpointsFailed = errors.New("all kiro endpoints failed")
	ErrUnauthorized       = errors.New("kiro upstream unauthorized")
)

type HTTPStatusError struct {
	Endpoint   string
	StatusCode int
	Body       string
}

func (e *HTTPStatusError) Error() string {
	if e == nil {
		return "kiro upstream error"
	}
	if e.Endpoint == "" {
		return fmt.Sprintf("kiro upstream returned HTTP %d: %s", e.StatusCode, e.Body)
	}
	return fmt.Sprintf("kiro upstream %s returned HTTP %d: %s", e.Endpoint, e.StatusCode, e.Body)
}

func (e *HTTPStatusError) Is(target error) bool {
	return target == ErrUnauthorized && (e.StatusCode == 401 || e.StatusCode == 403)
}
