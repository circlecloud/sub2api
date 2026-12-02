package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestOpenAISiwcWSDefaultDialerRejectsRedirects(t *testing.T) {
	for _, status := range []int{http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		for _, route := range []string{"same_origin", "cross_origin", "proxy"} {
			t.Run(fmt.Sprintf("%d/%s", status, route), func(t *testing.T) {
				var first, second atomic.Int32
				sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { second.Add(1); w.WriteHeader(http.StatusBadRequest) }))
				defer sink.Close()
				var redirectURL string
				origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/escaped" {
						second.Add(1)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					first.Add(1)
					if r.Header.Get("Authorization") != "Bearer synthetic-siwc" {
						t.Error("initial handshake did not carry its synthetic bearer")
					}
					w.Header().Set("Location", redirectURL)
					w.WriteHeader(status)
				}))
				defer origin.Close()
				redirectURL = origin.URL + "/escaped"
				if route != "same_origin" {
					redirectURL = sink.URL + "/escaped"
				}
				target, proxy := "ws"+strings.TrimPrefix(origin.URL, "http")+"/v1/responses", ""
				if route == "proxy" {
					target = "ws://siwc-offline.invalid/v1/responses"
					proxy = origin.URL
				}
				dialer := newDefaultOpenAIWSClientDialer()
				defer dialer.(openAIWSClientDialerCloser).Close()
				ctx, cancel := context.WithTimeout(WithHTTPUpstreamRedirectsDisabled(context.Background()), 3*time.Second)
				defer cancel()
				conn, got, _, err := dialer.Dial(ctx, target, http.Header{"Authorization": {"Bearer synthetic-siwc"}}, proxy)
				require.Error(t, err)
				require.Nil(t, conn)
				require.Equal(t, status, got)
				require.EqualValues(t, 1, first.Load())
				require.Zero(t, second.Load(), "redirect triggered a second handshake")
			})
		}
	}
}
