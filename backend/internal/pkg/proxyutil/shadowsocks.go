package proxyutil

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rand"
	"crypto/rc4"
	"crypto/sha1"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"time"

	aeadchacha20 "github.com/aead/chacha20"
	"github.com/aead/chacha20/chacha"
	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/hkdf"
)

type shadowsocksDialer struct {
	server string
	cipher shadowsocksCipher
	dialer *net.Dialer
}

type shadowsocksCipher interface {
	StreamConn(net.Conn) net.Conn
}

func newShadowsocksDialContext(proxyURL *url.URL) (func(context.Context, string, string) (net.Conn, error), error) {
	dialer, err := newShadowsocksDialer(proxyURL)
	if err != nil {
		return nil, err
	}
	return dialer.DialContext, nil
}

func newShadowsocksDialer(proxyURL *url.URL) (*shadowsocksDialer, error) {
	if proxyURL == nil {
		return nil, fmt.Errorf("shadowsocks proxy is required")
	}
	method := ""
	password := ""
	if proxyURL.User != nil {
		method = proxyURL.User.Username()
		password, _ = proxyURL.User.Password()
	}
	method = strings.TrimSpace(method)
	if method == "" || strings.TrimSpace(password) == "" || strings.TrimSpace(proxyURL.Host) == "" {
		return nil, fmt.Errorf("shadowsocks proxy requires method, password, and host")
	}
	ciph, err := pickShadowsocksCipher(method, password)
	if err != nil {
		return nil, err
	}
	return &shadowsocksDialer{server: proxyURL.Host, cipher: ciph, dialer: &net.Dialer{Timeout: 15 * time.Second}}, nil
}

func (d *shadowsocksDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return nil, fmt.Errorf("shadowsocks supports tcp only")
	}
	conn, err := d.dialer.DialContext(ctx, "tcp", d.server)
	if err != nil {
		return nil, err
	}
	addrPayload, err := shadowsocksTargetAddress(address)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	ssConn := d.cipher.StreamConn(conn)
	if _, err := ssConn.Write(addrPayload); err != nil {
		_ = ssConn.Close()
		return nil, err
	}
	return ssConn, nil
}

type shadowsocksAEADCipher struct {
	key      []byte
	makeAEAD func([]byte) (cipher.AEAD, error)
}

func (c *shadowsocksAEADCipher) StreamConn(conn net.Conn) net.Conn {
	return &shadowsocksAEADConn{Conn: conn, cipher: c}
}

func (c *shadowsocksAEADCipher) saltSize() int { return len(c.key) }

func (c *shadowsocksAEADCipher) encrypter(salt []byte) (cipher.AEAD, error) {
	return c.makeAEAD(shadowsocksHKDFSHA1(c.key, salt, len(c.key)))
}

func (c *shadowsocksAEADCipher) decrypter(salt []byte) (cipher.AEAD, error) {
	return c.encrypter(salt)
}

type shadowsocksAEADConn struct {
	net.Conn
	cipher *shadowsocksAEADCipher
	r      io.Reader
	w      io.Writer
}

func (c *shadowsocksAEADConn) initReader() error {
	if c.r != nil {
		return nil
	}
	salt := make([]byte, c.cipher.saltSize())
	if _, err := io.ReadFull(c.Conn, salt); err != nil {
		return err
	}
	aead, err := c.cipher.decrypter(salt)
	if err != nil {
		return err
	}
	c.r = newShadowsocksAEADReader(c.Conn, aead)
	return nil
}

func (c *shadowsocksAEADConn) Read(p []byte) (int, error) {
	if err := c.initReader(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

func (c *shadowsocksAEADConn) initWriter() error {
	if c.w != nil {
		return nil
	}
	salt := make([]byte, c.cipher.saltSize())
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return err
	}
	aead, err := c.cipher.encrypter(salt)
	if err != nil {
		return err
	}
	if _, err := c.Conn.Write(salt); err != nil {
		return err
	}
	c.w = newShadowsocksAEADWriter(c.Conn, aead)
	return nil
}

func (c *shadowsocksAEADConn) Write(p []byte) (int, error) {
	if err := c.initWriter(); err != nil {
		return 0, err
	}
	return c.w.Write(p)
}

type shadowsocksAEADWriter struct {
	w     io.Writer
	aead  cipher.AEAD
	nonce []byte
}

func newShadowsocksAEADWriter(w io.Writer, aead cipher.AEAD) io.Writer {
	return &shadowsocksAEADWriter{w: w, aead: aead, nonce: make([]byte, aead.NonceSize())}
}

func (w *shadowsocksAEADWriter) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		n := len(p)
		if n > 0x3fff {
			n = 0x3fff
		}
		var size [2]byte
		binary.BigEndian.PutUint16(size[:], uint16(n))
		sealedSize := w.aead.Seal(nil, w.nonce, size[:], nil)
		incrementNonce(w.nonce)
		sealedPayload := w.aead.Seal(nil, w.nonce, p[:n], nil)
		incrementNonce(w.nonce)
		if _, err := w.w.Write(append(sealedSize, sealedPayload...)); err != nil {
			return written, err
		}
		written += n
		p = p[n:]
	}
	return written, nil
}

type shadowsocksAEADReader struct {
	r      io.Reader
	aead   cipher.AEAD
	nonce  []byte
	buffer bytes.Buffer
}

func newShadowsocksAEADReader(r io.Reader, aead cipher.AEAD) io.Reader {
	return &shadowsocksAEADReader{r: r, aead: aead, nonce: make([]byte, aead.NonceSize())}
}

func (r *shadowsocksAEADReader) Read(p []byte) (int, error) {
	if r.buffer.Len() == 0 {
		chunk, err := r.readChunk()
		if err != nil {
			return 0, err
		}
		_, _ = r.buffer.Write(chunk)
	}
	return r.buffer.Read(p)
}

func (r *shadowsocksAEADReader) readChunk() ([]byte, error) {
	sealedSize := make([]byte, 2+r.aead.Overhead())
	if _, err := io.ReadFull(r.r, sealedSize); err != nil {
		return nil, err
	}
	sizeBytes, err := r.aead.Open(nil, r.nonce, sealedSize, nil)
	if err != nil {
		return nil, err
	}
	incrementNonce(r.nonce)
	size := int(binary.BigEndian.Uint16(sizeBytes))
	if size <= 0 || size > 0x3fff {
		return nil, fmt.Errorf("invalid shadowsocks chunk size %d", size)
	}
	sealedPayload := make([]byte, size+r.aead.Overhead())
	if _, err := io.ReadFull(r.r, sealedPayload); err != nil {
		return nil, err
	}
	payload, err := r.aead.Open(nil, r.nonce, sealedPayload, nil)
	if err != nil {
		return nil, err
	}
	incrementNonce(r.nonce)
	return payload, nil
}

type shadowsocksStreamCipher struct {
	ivSize    int
	encrypter func([]byte) cipher.Stream
	decrypter func([]byte) cipher.Stream
}

func (c *shadowsocksStreamCipher) StreamConn(conn net.Conn) net.Conn {
	return &shadowsocksStreamConn{Conn: conn, cipher: c}
}

type shadowsocksStreamConn struct {
	net.Conn
	cipher *shadowsocksStreamCipher
	r      io.Reader
	w      io.Writer
}

func (c *shadowsocksStreamConn) initReader() error {
	if c.r != nil {
		return nil
	}
	iv := make([]byte, c.cipher.ivSize)
	if _, err := io.ReadFull(c.Conn, iv); err != nil {
		return err
	}
	c.r = cipher.StreamReader{S: c.cipher.decrypter(iv), R: c.Conn}
	return nil
}

func (c *shadowsocksStreamConn) Read(p []byte) (int, error) {
	if err := c.initReader(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

func (c *shadowsocksStreamConn) initWriter() error {
	if c.w != nil {
		return nil
	}
	iv := make([]byte, c.cipher.ivSize)
	if _, err := io.ReadFull(rand.Reader, iv); err != nil {
		return err
	}
	if _, err := c.Conn.Write(iv); err != nil {
		return err
	}
	c.w = cipher.StreamWriter{S: c.cipher.encrypter(iv), W: c.Conn}
	return nil
}

func (c *shadowsocksStreamConn) Write(p []byte) (int, error) {
	if err := c.initWriter(); err != nil {
		return 0, err
	}
	return c.w.Write(p)
}

type shadowsocksPlainCipher struct{}

func (shadowsocksPlainCipher) StreamConn(conn net.Conn) net.Conn { return conn }

func pickShadowsocksCipher(method, password string) (shadowsocksCipher, error) {
	name := strings.ToUpper(strings.TrimSpace(method))
	if strings.HasPrefix(name, "2022-BLAKE3-") {
		return nil, fmt.Errorf("unsupported shadowsocks method %q: Shadowsocks 2022 is not implemented", method)
	}
	switch name {
	case "DUMMY", "NONE":
		return shadowsocksPlainCipher{}, nil
	case "CHACHA20-IETF-POLY1305":
		name = "AEAD_CHACHA20_POLY1305"
	case "XCHACHA20-IETF-POLY1305":
		name = "AEAD_XCHACHA20_POLY1305"
	case "AES-128-GCM":
		name = "AEAD_AES_128_GCM"
	case "AES-192-GCM":
		name = "AEAD_AES_192_GCM"
	case "AES-256-GCM":
		name = "AEAD_AES_256_GCM"
	}
	if ciph, ok, err := pickShadowsocksAEADCipher(name, password); ok || err != nil {
		return ciph, err
	}
	if ciph, ok, err := pickShadowsocksStreamCipher(name, password); ok || err != nil {
		return ciph, err
	}
	return nil, fmt.Errorf("unsupported shadowsocks method %q", method)
}

func pickShadowsocksAEADCipher(name, password string) (shadowsocksCipher, bool, error) {
	type aeadChoice struct {
		keySize  int
		makeAEAD func([]byte) (cipher.AEAD, error)
	}
	choices := map[string]aeadChoice{
		"AEAD_AES_128_GCM":        {16, shadowsocksAESGCM},
		"AEAD_AES_192_GCM":        {24, shadowsocksAESGCM},
		"AEAD_AES_256_GCM":        {32, shadowsocksAESGCM},
		"AEAD_CHACHA20_POLY1305":  {32, chacha20poly1305.New},
		"AEAD_XCHACHA20_POLY1305": {32, chacha20poly1305.NewX},
	}
	selected, ok := choices[name]
	if !ok {
		return nil, false, nil
	}
	return &shadowsocksAEADCipher{key: shadowsocksEVPBytesToKey(password, selected.keySize), makeAEAD: selected.makeAEAD}, true, nil
}

func pickShadowsocksStreamCipher(name, password string) (shadowsocksCipher, bool, error) {
	type streamChoice struct {
		keySize int
		ivSize  int
		stream  func(key, iv []byte) (cipher.Stream, error)
	}
	choices := map[string]streamChoice{
		"AES-128-CTR":   {16, aes.BlockSize, shadowsocksAESCTRStream},
		"AES-192-CTR":   {24, aes.BlockSize, shadowsocksAESCTRStream},
		"AES-256-CTR":   {32, aes.BlockSize, shadowsocksAESCTRStream},
		"AES-128-CFB":   {16, aes.BlockSize, shadowsocksAESCFBStream},
		"AES-192-CFB":   {24, aes.BlockSize, shadowsocksAESCFBStream},
		"AES-256-CFB":   {32, aes.BlockSize, shadowsocksAESCFBStream},
		"CHACHA20-IETF": {32, chacha.INonceSize, shadowsocksChacha20Stream},
		"XCHACHA20":     {32, chacha.XNonceSize, shadowsocksChacha20Stream},
		"CHACHA20":      {32, chacha.NonceSize, shadowsocksChacha20Stream},
		"RC4-MD5":       {16, 16, shadowsocksRC4MD5Stream},
	}
	selected, ok := choices[name]
	if !ok {
		return nil, false, nil
	}
	key := shadowsocksEVPBytesToKey(password, selected.keySize)
	streamFor := func(iv []byte) cipher.Stream {
		stream, err := selected.stream(key, iv)
		if err != nil {
			panic(err)
		}
		return stream
	}
	if strings.Contains(name, "-CFB") {
		return &shadowsocksStreamCipher{
			ivSize: selected.ivSize,
			encrypter: func(iv []byte) cipher.Stream {
				stream, err := shadowsocksAESCFBEncrypter(key, iv)
				if err != nil {
					panic(err)
				}
				return stream
			},
			decrypter: func(iv []byte) cipher.Stream {
				stream, err := shadowsocksAESCFBDecrypter(key, iv)
				if err != nil {
					panic(err)
				}
				return stream
			},
		}, true, nil
	}
	return &shadowsocksStreamCipher{ivSize: selected.ivSize, encrypter: streamFor, decrypter: streamFor}, true, nil
}

func shadowsocksAESGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func shadowsocksAESCTRStream(key, iv []byte) (cipher.Stream, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewCTR(block, iv), nil
}

func shadowsocksAESCFBStream(key, iv []byte) (cipher.Stream, error) {
	return shadowsocksAESCFBEncrypter(key, iv)
}

func shadowsocksAESCFBEncrypter(key, iv []byte) (cipher.Stream, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewCFBEncrypter(block, iv), nil
}

func shadowsocksAESCFBDecrypter(key, iv []byte) (cipher.Stream, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewCFBDecrypter(block, iv), nil
}

func shadowsocksChacha20Stream(key, iv []byte) (cipher.Stream, error) {
	return aeadchacha20.NewCipher(iv, key)
}

func shadowsocksRC4MD5Stream(key, iv []byte) (cipher.Stream, error) {
	h := md5.New()
	_, _ = h.Write(key)
	_, _ = h.Write(iv)
	return rc4.NewCipher(h.Sum(nil))
}

func shadowsocksHKDFSHA1(key, salt []byte, keyLen int) []byte {
	subKey := make([]byte, keyLen)
	reader := hkdf.New(sha1.New, key, salt, []byte("ss-subkey"))
	_, _ = io.ReadFull(reader, subKey)
	return subKey
}

func shadowsocksEVPBytesToKey(password string, keyLen int) []byte {
	var out []byte
	var prev []byte
	for len(out) < keyLen {
		h := md5.New()
		_, _ = h.Write(prev)
		_, _ = h.Write([]byte(password))
		prev = h.Sum(nil)
		out = append(out, prev...)
	}
	return out[:keyLen]
}

func shadowsocksTargetAddress(address string) ([]byte, error) {
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	port, err := net.LookupPort("tcp", portText)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(host)+7)
	if ip := net.ParseIP(host); ip != nil {
		if ipv4 := ip.To4(); ipv4 != nil {
			out = append(out, 0x01)
			out = append(out, ipv4...)
		} else {
			out = append(out, 0x04)
			out = append(out, ip.To16()...)
		}
	} else {
		if len(host) > 255 {
			return nil, fmt.Errorf("shadowsocks target host too long")
		}
		out = append(out, 0x03, byte(len(host)))
		out = append(out, host...)
	}
	var portBytes [2]byte
	binary.BigEndian.PutUint16(portBytes[:], uint16(port))
	out = append(out, portBytes[:]...)
	return out, nil
}

func incrementNonce(nonce []byte) {
	for i := range nonce {
		nonce[i]++
		if nonce[i] != 0 {
			return
		}
	}
}
