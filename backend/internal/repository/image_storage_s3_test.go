//go:build unit

package repository

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/config"
)

func TestS3ImageStorageSaveDelivery(t *testing.T) {
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="12"><rect width="16" height="12"/></svg>`)
	png := []byte("\x89PNG\r\n\x1a\nfake-png-payload")
	for _, tt := range []struct {
		name, contentType, extension, wantType string
		data                                   []byte
		isSVG                                  bool
	}{
		{name: "SVG", contentType: "image/svg+xml", extension: ".svg", wantType: "image/svg+xml", data: svg, isSVG: true},
		{name: "SVG with parameters", contentType: "Image/SVG+XML; charset=utf-8", extension: ".svg", wantType: "image/svg+xml", data: svg, isSVG: true},
		{name: "PNG", contentType: "image/png", extension: ".png", wantType: "image/png", data: png},
		{name: "GIF", contentType: "image/gif", extension: ".gif", wantType: "image/gif", data: []byte("GIF89a-original-animation")},
	} {
		for _, publicBaseURL := range []string{"", "https://cdn.example.test/"} {
			mode := "private"
			if publicBaseURL != "" {
				mode = "public"
			}
			t.Run(tt.name+"/"+mode, func(t *testing.T) {
				type upload struct {
					method, path, contentType, disposition string
					data                                   []byte
					err                                    error
				}
				uploads := make(chan upload, 1)
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					data, err := io.ReadAll(r.Body)
					uploads <- upload{
						method: r.Method, path: r.URL.Path,
						contentType: r.Header.Get("Content-Type"), disposition: r.Header.Get("Content-Disposition"),
						data: data, err: err,
					}
					w.WriteHeader(http.StatusOK)
				}))
				defer server.Close()

				storage, err := NewS3ImageStorage(context.Background(), &config.ImageStorageConfig{
					Endpoint: server.URL, Region: "us-east-1", Bucket: "image-bucket",
					AccessKeyID: "test-ak", SecretAccessKey: "test-sk", ForcePathStyle: true,
					PublicBaseURL: publicBaseURL, PresignExpiry: 2,
				})
				require.NoError(t, err)
				require.True(t, storage.SupportsSafeSVGDelivery())
				key := "images/imgtask_abc-0" + tt.extension

				downloadURL, err := storage.Save(context.Background(), key, tt.contentType, tt.data)
				require.NoError(t, err)
				var got upload
				select {
				case got = <-uploads:
				default:
					t.Fatal("expected a local S3 upload")
				}
				require.NoError(t, got.err)
				require.Equal(t, http.MethodPut, got.method)
				require.Equal(t, "/image-bucket/"+key, got.path)
				require.Equal(t, tt.wantType, got.contentType)
				require.Equal(t, tt.data, got.data)
				if tt.isSVG {
					require.Equal(t, "attachment", got.disposition)
				} else {
					require.Empty(t, got.disposition)
				}

				if publicBaseURL != "" && !tt.isSVG {
					require.Equal(t, "https://cdn.example.test/"+key, downloadURL)
					return
				}
				// 仅核对兼容 S3 的签名请求参数；mock 不代表真实 CDN 的安全响应头配置。
				parsed, err := url.Parse(downloadURL)
				require.NoError(t, err)
				origin, err := url.Parse(server.URL)
				require.NoError(t, err)
				require.Equal(t, origin.Host, parsed.Host)
				require.Equal(t, "/image-bucket/"+key, parsed.Path)
				require.Equal(t, "7200", parsed.Query().Get("X-Amz-Expires"))
				require.NotEmpty(t, parsed.Query().Get("X-Amz-Signature"))
				if tt.isSVG {
					require.Equal(t, "attachment", parsed.Query().Get("response-content-disposition"))
				} else {
					require.Empty(t, parsed.Query().Get("response-content-disposition"))
				}
			})
		}
	}
}

func TestS3ImageStorageSVGUploadFailure(t *testing.T) {
	for _, publicBaseURL := range []string{"", "https://cdn.example.test"} {
		t.Run(publicBaseURL, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(http.StatusForbidden)
				_, _ = io.WriteString(w, `<Error><Code>AccessDenied</Code><Message>denied</Message></Error>`)
			}))
			defer server.Close()
			storage, err := NewS3ImageStorage(context.Background(), &config.ImageStorageConfig{
				Endpoint: server.URL, Region: "us-east-1", Bucket: "image-bucket",
				AccessKeyID: "test-ak", SecretAccessKey: "test-sk", ForcePathStyle: true,
				PublicBaseURL: publicBaseURL,
			})
			require.NoError(t, err)

			downloadURL, err := storage.Save(context.Background(), "images/failed.svg", "image/svg+xml", []byte(`<svg/>`))
			require.ErrorContains(t, err, "S3 PutObject")
			require.Empty(t, downloadURL)
		})
	}
}
