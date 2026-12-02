//go:build unit

package service

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/httpclient"
	"github.com/stretchr/testify/require"
)

// A local AES-128-CFB SS peer: verifies the encrypted destination header before
// forwarding. It uses the standard library independently of the production dialer.
func startAdminProxySSPeer(t *testing.T, targetAddress, password string) (string, *atomic.Int64) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	connections := &atomic.Int64{}
	var workers sync.WaitGroup
	acceptDone := make(chan struct{})
	go func() {
		defer close(acceptDone)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			connections.Add(1)
			workers.Add(1)
			go func() {
				defer workers.Done()
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
				key := md5.Sum([]byte(password))
				block, err := aes.NewCipher(key[:])
				if err != nil {
					return
				}
				iv := make([]byte, aes.BlockSize)
				if _, err = io.ReadFull(conn, iv); err != nil {
					return
				}
				reader := &cipher.StreamReader{S: cipher.NewCFBDecrypter(block, iv), R: conn}
				// The HTTP fixture uses an IPv4 literal, so its SS header is ATYP + IP + port.
				header := make([]byte, 7)
				if _, err = io.ReadFull(reader, header); err != nil {
					return
				}
				if header[0] != 1 {
					return
				}
				address := net.JoinHostPort(net.IP(header[1:5]).String(), strconv.Itoa(int(binary.BigEndian.Uint16(header[5:7]))))
				if address != targetAddress {
					return
				}
				upstream, err := net.DialTimeout("tcp", address, time.Second)
				if err != nil {
					return
				}
				defer upstream.Close()
				_ = upstream.SetDeadline(time.Now().Add(5 * time.Second))
				if _, err = rand.Read(iv); err != nil {
					return
				}
				if _, err = conn.Write(iv); err != nil {
					return
				}
				writer := &cipher.StreamWriter{S: cipher.NewCFBEncrypter(block, iv), W: conn}
				copied := make(chan struct{})
				go func() { defer close(copied); _, _ = io.Copy(upstream, reader) }()
				_, _ = io.Copy(writer, upstream)
				_ = conn.Close()
				_ = upstream.Close()
				<-copied
			}()
		}
	}()
	t.Cleanup(func() { _ = listener.Close(); <-acceptDone; workers.Wait() })
	u := &url.URL{Scheme: "ss", Host: listener.Addr().String(), User: url.UserPassword("aes-128-cfb", password)}
	return u.String(), connections
}

func localAdminProxyProber(target string) ProxyExitInfoProber {
	return adminProxyProbeFunc(func(ctx context.Context, raw string) (*ProxyExitInfo, int64, error) {
		client, err := httpclient.GetClient(httpclient.Options{ProxyURL: raw, Timeout: 2 * time.Second})
		if err != nil {
			return nil, 0, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, 0, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, 0, err
		}
		defer resp.Body.Close()
		_, err = io.Copy(io.Discard, resp.Body)
		if err != nil {
			return nil, 0, err
		}
		if resp.StatusCode != http.StatusOK {
			return nil, 0, fmt.Errorf("unexpected status")
		}
		return &ProxyExitInfo{IP: "192.0.2.1"}, 1, nil
	})
}

func TestAdminProxyPoolSSOutbound(t *testing.T) {
	for _, quality := range []bool{false, true} {
		for _, healthy := range []bool{false, true} {
			t.Run(fmt.Sprintf("quality=%t/healthy=%t", quality, healthy), func(t *testing.T) {
				var targetRequests atomic.Int64
				target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					targetRequests.Add(1)
					w.Header().Set("Connection", "close")
					_, _ = io.WriteString(w, "ok")
				}))
				defer target.Close()
				// Establish that direct access would work, then count only probe traffic.
				resp, err := http.Get(target.URL)
				require.NoError(t, err)
				_ = resp.Body.Close()
				targetRequests.Store(0)
				targetURL, err := url.Parse(target.URL)
				require.NoError(t, err)
				// The peer derives its key from the exact password, including surrounding whitespace.
				raw, connections := startAdminProxySSPeer(t, targetURL.Host, " \tp@ss:/?#word\r\n ")
				if !healthy {
					// Reserve then close a local port so the selected SS endpoint refuses connections.
					listener, err := net.Listen("tcp", "127.0.0.1:0")
					require.NoError(t, err)
					u, err := url.Parse(raw)
					require.NoError(t, err)
					u.Host = listener.Addr().String()
					require.NoError(t, listener.Close())
					raw = u.String()
				}
				member := adminProbeMember(raw, "ss")
				svc := adminProbePoolService([]ProxyPoolMember{member})
				svc.proxyProber = localAdminProxyProber(target.URL)
				svc.proxyQualityProbeTargets = []proxyQualityTarget{
					{Target: "local-one", URL: target.URL, Method: http.MethodGet, AllowedStatuses: map[int]struct{}{http.StatusOK: {}}},
					{Target: "local-two", URL: target.URL, Method: http.MethodGet, AllowedStatuses: map[int]struct{}{http.StatusOK: {}}},
				}
				// A second member makes accidental re-selection visible: the next member cannot dial.
				second := adminProbeMember("ss://aes-128-cfb:password@127.0.0.1:0", "ss")
				second.ID = 2
				svc.proxyResolver = NewProxyResolver(&proxyResolverMemberRepoStub{members: []ProxyPoolMember{member, second}})
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if quality {
					result, err := svc.CheckProxyQuality(ctx, 9)
					require.NoError(t, err)
					if healthy {
						require.Equal(t, 3, result.PassedCount)
						require.Zero(t, result.FailedCount)
					} else {
						require.Equal(t, 1, result.FailedCount)
						require.Len(t, result.Items, 1)
					}
				} else {
					result, err := svc.TestProxy(ctx, 9)
					require.NoError(t, err)
					require.Equal(t, healthy, result.Success)
				}
				if healthy {
					expected := int64(1)
					if quality {
						expected = 3
					}
					require.Equal(t, expected, targetRequests.Load())
					require.Equal(t, expected, connections.Load())
				} else {
					require.Zero(t, targetRequests.Load())
					require.Zero(t, connections.Load())
				}
				// Exactly one selection was consumed by the entire operation.
				next, err := svc.proxyResolver.Resolve(ctx, ResolveProxyInput{Proxy: svc.proxyRepo.(*proxyRepoStub).proxy})
				require.NoError(t, err)
				require.Equal(t, int64(2), *next.MemberID)
			})
		}
	}
}
