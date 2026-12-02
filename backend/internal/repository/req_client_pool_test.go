package repository

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"encoding/binary"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/Wei-Shaw/sub2api/internal/pkg/servertiming"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/hkdf"
)

func forceHTTPVersion(t *testing.T, client *req.Client) string {
	t.Helper()
	transport := client.GetTransport()
	field := reflect.ValueOf(transport).Elem().FieldByName("forceHttpVersion")
	require.True(t, field.IsValid(), "forceHttpVersion field not found")
	require.True(t, field.CanAddr(), "forceHttpVersion field not addressable")
	return reflect.NewAt(field.Type(), unsafe.Pointer(field.UnsafeAddr())).Elem().String()
}

func TestGetSharedReqClient_ForceHTTP2SeparatesCache(t *testing.T) {
	sharedReqClients = sync.Map{}
	base := reqClientOptions{
		ProxyURL: "http://proxy.local:8080",
		Timeout:  time.Second,
	}
	clientDefault, err := getSharedReqClient(base)
	require.NoError(t, err)

	force := base
	force.ForceHTTP2 = true
	clientForce, err := getSharedReqClient(force)
	require.NoError(t, err)

	require.NotSame(t, clientDefault, clientForce)
	require.NotEqual(t, buildReqClientKey(base), buildReqClientKey(force))
}

func TestGetSharedReqClient_ReuseCachedClient(t *testing.T) {
	sharedReqClients = sync.Map{}
	opts := reqClientOptions{
		ProxyURL: "http://proxy.local:8080",
		Timeout:  2 * time.Second,
	}
	first, err := getSharedReqClient(opts)
	require.NoError(t, err)
	second, err := getSharedReqClient(opts)
	require.NoError(t, err)
	require.Same(t, first, second)
}

func TestGetSharedReqClient_IgnoresNonClientCache(t *testing.T) {
	sharedReqClients = sync.Map{}
	opts := reqClientOptions{
		ProxyURL: " http://proxy.local:8080 ",
		Timeout:  3 * time.Second,
	}
	key := buildReqClientKey(opts)
	sharedReqClients.Store(key, "invalid")

	client, err := getSharedReqClient(opts)
	require.NoError(t, err)

	require.NotNil(t, client)
	loaded, ok := sharedReqClients.Load(key)
	require.True(t, ok)
	require.IsType(t, "invalid", loaded)
}

func TestGetSharedReqClient_ImpersonateAndProxy(t *testing.T) {
	sharedReqClients = sync.Map{}
	opts := reqClientOptions{
		ProxyURL:    "  http://proxy.local:8080  ",
		Timeout:     4 * time.Second,
		Impersonate: true,
	}
	client, err := getSharedReqClient(opts)
	require.NoError(t, err)

	require.NotNil(t, client)
	require.Equal(t, "http://proxy.local:8080|4s|true|false", buildReqClientKey(opts))
}

func TestGetSharedReqClient_InvalidProxyURL(t *testing.T) {
	sharedReqClients = sync.Map{}
	opts := reqClientOptions{
		ProxyURL: "://missing-scheme",
		Timeout:  time.Second,
	}
	_, err := getSharedReqClient(opts)
	require.Error(t, err)
	require.Contains(t, err.Error(), "invalid proxy URL")
}

func TestGetSharedReqClient_ProxyURLMissingHost(t *testing.T) {
	sharedReqClients = sync.Map{}
	opts := reqClientOptions{
		ProxyURL: "http://",
		Timeout:  time.Second,
	}
	_, err := getSharedReqClient(opts)
	require.Error(t, err)
	require.Contains(t, err.Error(), "proxy URL missing host")
}

func TestCreateOpenAIReqClient_Timeout120Seconds(t *testing.T) {
	sharedReqClients = sync.Map{}
	client, err := createOpenAIReqClient("http://proxy.local:8080")
	require.NoError(t, err)
	require.Equal(t, 120*time.Second, client.GetClient().Timeout)
}

func TestCreateGeminiReqClient_ForceHTTP2Disabled(t *testing.T) {
	sharedReqClients = sync.Map{}
	client, err := createGeminiReqClient("http://proxy.local:8080")
	require.NoError(t, err)
	require.Equal(t, "", forceHTTPVersion(t, client))
}

func TestInstrumentReqClientRecordsDependency(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	collector := servertiming.New(time.Now())
	ctx := servertiming.WithCollector(context.Background(), collector)
	client := instrumentReqClient(req.C())
	response, err := client.R().SetContext(ctx).Get(server.URL)
	require.NoError(t, err)
	require.Equal(t, http.StatusNoContent, response.StatusCode)

	header := collector.HeaderValue(time.Now(), "bypass")
	require.True(t, strings.Contains(header, "dep_http;dur="), header)
}

func TestGetSharedReqClient_ImpersonateUsesFirefoxFingerprint(t *testing.T) {
	sharedReqClients = sync.Map{}
	client, err := getSharedReqClient(reqClientOptions{Timeout: time.Second, Impersonate: true})
	require.NoError(t, err)
	// chatgpt.com 的 Cloudflare 会质询 req 内置的 Chrome/120 伪装，必须保持 Firefox 指纹。
	require.Contains(t, client.Headers.Get("User-Agent"), "Firefox/")
	require.NotContains(t, client.Headers.Get("User-Agent"), "Chrome/")
}

func TestGetSharedReqClient_ShadowsocksForwardsHTTP(t *testing.T) {
	upstream := newLocalTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/ss-check", r.URL.Path)
		assert.Empty(t, r.Header.Get("Proxy-Authorization"))
		_, _ = io.WriteString(w, "through-ss")
	}))
	defer upstream.Close()
	proxy := newTestShadowsocksProxy(t, upstream.Listener.Addr().String())
	opts := reqClientOptions{ProxyURL: "  " + proxy.URL + "  ", Timeout: 3 * time.Second}
	client, err := getSharedReqClient(opts)
	require.NoError(t, err)
	t.Cleanup(client.CloseIdleConnections)
	require.Nil(t, client.GetTransport().Proxy)
	require.NotNil(t, client.GetTransport().DialContext)
	cached, err := getSharedReqClient(opts)
	require.NoError(t, err)
	require.Same(t, client, cached)

	collector := servertiming.New(time.Now())
	ctx := servertiming.WithCollector(context.Background(), collector)
	response, err := client.R().SetContext(ctx).Get(upstream.URL + "/ss-check")
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, response.StatusCode)
	require.Equal(t, "through-ss", response.String())
	require.Contains(t, collector.HeaderValue(time.Now(), "bypass"), "dep_http;dur=")
	requireTestShadowsocksTarget(t, proxy, upstream.Listener.Addr().String())
}

func TestGetSharedReqClient_ShadowsocksPreservesTLSAndHTTP2(t *testing.T) {
	if !localListenerAvailable() {
		t.Skipf("local listeners are not permitted: %v", canListenErr)
	}
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, 2, r.ProtoMajor)
		assert.Empty(t, r.Header.Get("Proxy-Authorization"))
		_, _ = io.WriteString(w, "tls-through-ss")
	}))
	upstream.EnableHTTP2 = true
	upstream.StartTLS()
	defer upstream.Close()
	proxy := newTestShadowsocksProxy(t, upstream.Listener.Addr().String())

	for _, impersonate := range []bool{false, true} {
		t.Run(fmt.Sprintf("impersonate=%t", impersonate), func(t *testing.T) {
			opts := reqClientOptions{ProxyURL: proxy.URL, Timeout: 3 * time.Second, Impersonate: impersonate}
			client, err := getSharedReqClient(opts)
			require.NoError(t, err)
			t.Cleanup(client.CloseIdleConnections)
			directOpts := opts
			directOpts.ProxyURL = ""
			direct, err := getSharedReqClient(directOpts)
			require.NoError(t, err)
			t.Cleanup(direct.CloseIdleConnections)
			require.Equal(t, opts.Timeout, client.GetClient().Timeout)
			require.Equal(t, "", forceHTTPVersion(t, client))
			require.Equal(t, direct.GetTransport().TLSClientConfig, client.GetTransport().TLSClientConfig)
			require.Equal(t, direct.GetTransport().TLSHandshakeTimeout, client.GetTransport().TLSHandshakeTimeout)
			require.Equal(t, reflect.ValueOf(direct.GetTransport().TLSHandshakeContext).Pointer(), reflect.ValueOf(client.GetTransport().TLSHandshakeContext).Pointer())
			require.Equal(t, direct.Headers, client.Headers)
			if impersonate {
				require.Contains(t, client.Headers.Get("User-Agent"), "Firefox/")
			}

			// Trust only the local fixture certificate; production TLS verification remains unchanged.
			client.SetRootCertFromString(string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: upstream.Certificate().Raw})))
			response, err := client.R().Get(upstream.URL)
			require.NoError(t, err)
			require.Equal(t, "HTTP/2.0", response.Proto)
			require.Equal(t, "tls-through-ss", response.String())
			requireTestShadowsocksTarget(t, proxy, upstream.Listener.Addr().String())
		})
	}
}

func TestGetSharedReqClient_ShadowsocksPreservesForceHTTP2Option(t *testing.T) {
	base := reqClientOptions{ProxyURL: "ss://aes-256-gcm:public-fixture@127.0.0.1:1", Timeout: 2 * time.Second, Impersonate: true}
	client, err := getSharedReqClient(base)
	require.NoError(t, err)
	t.Cleanup(client.CloseIdleConnections)
	forced := base
	forced.ForceHTTP2 = true
	forcedClient, err := getSharedReqClient(forced)
	require.NoError(t, err)
	t.Cleanup(forcedClient.CloseIdleConnections)
	require.NotSame(t, client, forcedClient)
	require.Equal(t, "", forceHTTPVersion(t, client))
	require.Equal(t, "2", forceHTTPVersion(t, forcedClient))
	require.Nil(t, forcedClient.GetTransport().Proxy)
	require.NotNil(t, forcedClient.GetTransport().DialContext)
	cached, err := getSharedReqClient(forced)
	require.NoError(t, err)
	require.Same(t, forcedClient, cached)
}

func TestGetSharedReqClient_ShadowsocksHonorsTimeout(t *testing.T) {
	upstream := newLocalTestServer(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer upstream.Close()
	proxy := newTestShadowsocksProxy(t, upstream.Listener.Addr().String())
	client, err := getSharedReqClient(reqClientOptions{ProxyURL: proxy.URL, Timeout: 50 * time.Millisecond})
	require.NoError(t, err)
	t.Cleanup(client.CloseIdleConnections)
	started := time.Now()
	_, err = client.R().Get(upstream.URL)
	require.Error(t, err)
	var netErr net.Error
	require.ErrorAs(t, err, &netErr)
	require.True(t, netErr.Timeout())
	require.Less(t, time.Since(started), 2*time.Second)
	requireTestShadowsocksTarget(t, proxy, upstream.Listener.Addr().String())
}

func TestGetSharedReqClient_InvalidShadowsocksNotCached(t *testing.T) {
	for _, raw := range []string{
		"ss://127.0.0.1:1",
		"ss://aes-256-gcm@127.0.0.1:1",
		"ss://aes-256-gcm:@127.0.0.1:1",
		"ss://aes-256-gcm:%20%20@127.0.0.1:1",
		"ss://unsupported-cipher:public-fixture@127.0.0.1:1",
		"ss://2022-blake3-aes-256-gcm:public-fixture@127.0.0.1:1",
	} {
		t.Run(raw, func(t *testing.T) {
			opts := reqClientOptions{ProxyURL: raw, Timeout: time.Second}
			for range 2 {
				client, err := getSharedReqClient(opts)
				require.Error(t, err)
				require.Nil(t, client)
				_, cached := sharedReqClients.Load(buildReqClientKey(opts))
				require.False(t, cached)
			}
		})
	}
}

func TestGetSharedReqClient_ExistingProxyProtocols(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/resource", nil)
	for _, scheme := range []string{"http", "https", "socks5", "socks5h"} {
		t.Run(scheme, func(t *testing.T) {
			client, err := getSharedReqClient(reqClientOptions{ProxyURL: "  " + scheme + "://user:public-fixture@127.0.0.1:12345  ", Timeout: time.Second})
			require.NoError(t, err)
			t.Cleanup(client.CloseIdleConnections)
			require.NotNil(t, client.GetTransport().Proxy)
			proxy, err := client.GetTransport().Proxy(request)
			require.NoError(t, err)
			if scheme == "socks5" {
				scheme = "socks5h"
			}
			require.Equal(t, scheme+"://user:public-fixture@127.0.0.1:12345", proxy.String())
			baseline := req.C()
			t.Cleanup(baseline.CloseIdleConnections)
			require.Equal(t, reflect.ValueOf(baseline.GetTransport().DialContext).Pointer(), reflect.ValueOf(client.GetTransport().DialContext).Pointer())
		})
	}
	t.Run("direct", func(t *testing.T) {
		upstream := newLocalTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Empty(t, r.Header.Get("Proxy-Authorization"))
			w.WriteHeader(http.StatusNoContent)
		}))
		defer upstream.Close()
		client, err := getSharedReqClient(reqClientOptions{ProxyURL: " \t ", Timeout: time.Second})
		require.NoError(t, err)
		t.Cleanup(client.CloseIdleConnections)
		proxy, err := client.GetTransport().Proxy(request)
		require.NoError(t, err)
		require.Nil(t, proxy)
		response, err := client.R().Get(upstream.URL)
		require.NoError(t, err)
		require.Equal(t, http.StatusNoContent, response.StatusCode)
	})
}

const testShadowsocksPassword = "local-ss-test-password"

type testShadowsocksProxy struct {
	URL     string
	targets <-chan string
}

// newTestShadowsocksProxy terminates real AES-256-GCM SS streams and forwards only
// to the specified local fixture. Successful forwarding requires authenticated
// SS records, not HTTP CONNECT or reversible Basic proxy authentication.
func newTestShadowsocksProxy(t *testing.T, upstreamAddr string) *testShadowsocksProxy {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	targets := make(chan string, 16)
	var connections sync.Map
	var workers sync.WaitGroup
	acceptDone := make(chan struct{})
	go func() {
		defer close(acceptDone)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			connections.Store(conn, struct{}{})
			workers.Add(1)
			go func() {
				defer workers.Done()
				defer connections.Delete(conn)
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
				if err := forwardTestShadowsocks(conn, upstreamAddr, targets); err != nil {
					t.Errorf("local Shadowsocks forwarding: %v", err)
				}
			}()
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-acceptDone
		connections.Range(func(key, _ any) bool {
			_ = key.(net.Conn).Close()
			return true
		})
		workers.Wait()
	})
	return &testShadowsocksProxy{
		URL:     (&url.URL{Scheme: "ss", Host: listener.Addr().String(), User: url.UserPassword("aes-256-gcm", testShadowsocksPassword)}).String(),
		targets: targets,
	}
}

func requireTestShadowsocksTarget(t *testing.T, proxy *testShadowsocksProxy, want string) {
	t.Helper()
	select {
	case target := <-proxy.targets:
		require.Equal(t, want, target)
	case <-time.After(3 * time.Second):
		t.Fatal("request did not traverse the local Shadowsocks proxy")
	}
}

func forwardTestShadowsocks(conn net.Conn, upstreamAddr string, targets chan<- string) error {
	first := md5.Sum([]byte(testShadowsocksPassword))
	second := md5.Sum(append(first[:], []byte(testShadowsocksPassword)...))
	key := append(first[:], second[:]...)
	salt := make([]byte, len(key))
	if _, err := io.ReadFull(conn, salt); err != nil {
		return err
	}
	if bytes.HasPrefix(salt, []byte("CONNECT ")) || bytes.Contains(salt, []byte("Proxy-Authorization")) {
		return fmt.Errorf("plaintext HTTP proxy request received instead of SS handshake")
	}
	decrypt, err := testShadowsocksAEAD(key, salt)
	if err != nil {
		return err
	}
	reader := &testShadowsocksReader{reader: conn, aead: decrypt, nonce: make([]byte, decrypt.NonceSize())}
	target, err := readTestShadowsocksTarget(reader)
	if err != nil {
		return fmt.Errorf("decrypt SS target: %w", err)
	}
	targets <- target
	upstream, err := net.DialTimeout("tcp", upstreamAddr, time.Second)
	if err != nil {
		return err
	}
	defer upstream.Close()
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	encrypt, err := testShadowsocksAEAD(key, salt)
	if err != nil {
		return err
	}
	if _, err := conn.Write(salt); err != nil {
		return err
	}
	writer := &testShadowsocksWriter{writer: conn, aead: encrypt, nonce: make([]byte, encrypt.NonceSize())}
	copied := make(chan struct{})
	go func() {
		defer close(copied)
		_, _ = io.Copy(writer, upstream)
		_ = conn.Close()
	}()
	_, _ = io.Copy(upstream, reader)
	_ = upstream.Close()
	_ = conn.Close()
	<-copied
	return nil
}

func readTestShadowsocksTarget(reader io.Reader) (string, error) {
	var header [2]byte
	if _, err := io.ReadFull(reader, header[:1]); err != nil {
		return "", err
	}
	var host string
	switch header[0] {
	case 1, 4:
		size := net.IPv4len
		if header[0] == 4 {
			size = net.IPv6len
		}
		ip := make(net.IP, size)
		if _, err := io.ReadFull(reader, ip); err != nil {
			return "", err
		}
		host = ip.String()
	case 3:
		if _, err := io.ReadFull(reader, header[:1]); err != nil {
			return "", err
		}
		name := make([]byte, int(header[0]))
		if _, err := io.ReadFull(reader, name); err != nil {
			return "", err
		}
		host = string(name)
	default:
		return "", fmt.Errorf("invalid SS address type: %d", header[0])
	}
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		return "", err
	}
	return net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(header[:])))), nil
}

func testShadowsocksAEAD(key, salt []byte) (cipher.AEAD, error) {
	subkey := make([]byte, len(key))
	if _, err := io.ReadFull(hkdf.New(sha1.New, key, salt, []byte("ss-subkey")), subkey); err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(subkey)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func incrementTestShadowsocksNonce(nonce []byte) {
	for i := range nonce {
		nonce[i]++
		if nonce[i] != 0 {
			return
		}
	}
}

type testShadowsocksReader struct {
	reader io.Reader
	aead   cipher.AEAD
	nonce  []byte
	buffer bytes.Buffer
}

func (r *testShadowsocksReader) Read(p []byte) (int, error) {
	if r.buffer.Len() == 0 {
		sealedSize := make([]byte, 2+r.aead.Overhead())
		if _, err := io.ReadFull(r.reader, sealedSize); err != nil {
			return 0, err
		}
		sizeBytes, err := r.aead.Open(nil, r.nonce, sealedSize, nil)
		if err != nil {
			return 0, err
		}
		incrementTestShadowsocksNonce(r.nonce)
		size := int(binary.BigEndian.Uint16(sizeBytes))
		if size == 0 || size > 0x3fff {
			return 0, fmt.Errorf("invalid SS record size: %d", size)
		}
		sealedPayload := make([]byte, size+r.aead.Overhead())
		if _, err := io.ReadFull(r.reader, sealedPayload); err != nil {
			return 0, err
		}
		payload, err := r.aead.Open(nil, r.nonce, sealedPayload, nil)
		if err != nil {
			return 0, err
		}
		incrementTestShadowsocksNonce(r.nonce)
		_, _ = r.buffer.Write(payload)
	}
	return r.buffer.Read(p)
}

type testShadowsocksWriter struct {
	writer io.Writer
	aead   cipher.AEAD
	nonce  []byte
}

func (w *testShadowsocksWriter) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		size := min(len(p), 0x3fff)
		var header [2]byte
		binary.BigEndian.PutUint16(header[:], uint16(size))
		record := w.aead.Seal(nil, w.nonce, header[:], nil)
		incrementTestShadowsocksNonce(w.nonce)
		record = append(record, w.aead.Seal(nil, w.nonce, p[:size], nil)...)
		incrementTestShadowsocksNonce(w.nonce)
		if _, err := w.writer.Write(record); err != nil {
			return written, err
		}
		written += size
		p = p[size:]
	}
	return written, nil
}
