//go:build unit

package repository

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestS3BackupStore_UploadFile(t *testing.T) {
	var received []byte
	var receivedLength int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPut, r.Method)
		receivedLength = r.ContentLength
		var err error
		received, err = io.ReadAll(r.Body)
		require.NoError(t, err)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client, err := newS3Client(context.Background(), s3ClientParams{
		Endpoint:        server.URL,
		Region:          "auto",
		AccessKeyID:     "test-ak",
		SecretAccessKey: "test-sk",
		ForcePathStyle:  true,
	})
	require.NoError(t, err)

	content := []byte("streamed backup payload")
	filePath := t.TempDir() + "/part.gz"
	require.NoError(t, os.WriteFile(filePath, content, 0o600))

	store := &S3BackupStore{client: client, bucket: "backup-bucket"}
	size, err := store.UploadFile(context.Background(), "backup/part-1", filePath, "application/octet-stream")
	require.NoError(t, err)
	require.Equal(t, int64(len(content)), size)
	require.Equal(t, int64(len(content)), receivedLength)
	require.Equal(t, content, received)
}

func TestNewS3ObjectStoreFactory_WithProxyURLConfiguresHTTPClient(t *testing.T) {
	store, err := NewS3ObjectStoreFactory()(context.Background(), &service.S3CompatibleConfig{
		Region:          "us-east-1",
		Bucket:          "bucket",
		AccessKeyID:     "AKID",
		SecretAccessKey: "secret",
		ProxyURL:        "http://proxy.local:8080",
	})
	require.NoError(t, err)

	s3Store, ok := store.(*S3BackupStore)
	require.True(t, ok)

	httpClient, ok := s3Store.client.Options().HTTPClient.(*http.Client)
	require.True(t, ok, "expected factory to install a custom http.Client when proxy_url is set")
	require.NotNil(t, httpClient.Transport, "expected proxy-aware client to install a custom transport")
}

func TestNewS3ObjectStoreFactory_WithoutProxyURLKeepsDefaultHTTPClient(t *testing.T) {
	store, err := NewS3ObjectStoreFactory()(context.Background(), &service.S3CompatibleConfig{
		Region:          "us-east-1",
		Bucket:          "bucket",
		AccessKeyID:     "AKID",
		SecretAccessKey: "secret",
	})
	require.NoError(t, err)

	s3Store, ok := store.(*S3BackupStore)
	require.True(t, ok)

	_, ok = s3Store.client.Options().HTTPClient.(*http.Client)
	require.False(t, ok, "expected empty proxy_url to keep the SDK default HTTP client")
}

func TestS3BackupStore_HeadBucketWithProxyURLUsesProxy(t *testing.T) {
	seen := make(chan string, 1)
	proxySrv := newLocalTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.RequestURI
		w.WriteHeader(http.StatusOK)
	}))
	defer proxySrv.Close()

	store, err := NewS3ObjectStoreFactory()(context.Background(), &service.S3CompatibleConfig{
		Endpoint:        "http://storage.invalid",
		Region:          "us-east-1",
		Bucket:          "bucket",
		AccessKeyID:     "AKID",
		SecretAccessKey: "secret",
		ForcePathStyle:  true,
		ProxyURL:        proxySrv.URL,
	})
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	require.NoError(t, store.HeadBucket(ctx))

	select {
	case uri := <-seen:
		require.Contains(t, uri, "http://storage.invalid")
		require.Contains(t, uri, "/bucket")
	default:
		require.Fail(t, "expected request to be sent through proxy server")
	}
}
