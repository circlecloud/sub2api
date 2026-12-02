package service

import (
	"context"
	"io"
	"time"
)

type ObjectStore interface {
	Upload(ctx context.Context, key string, body io.Reader, contentType string) (sizeBytes int64, err error)
	Download(ctx context.Context, key string) (io.ReadCloser, error)
	Delete(ctx context.Context, key string) error
	PresignURL(ctx context.Context, key string, expiry time.Duration) (string, error)
	HeadBucket(ctx context.Context) error
}

type ObjectStoreFactory func(ctx context.Context, cfg *S3CompatibleConfig) (ObjectStore, error)

type S3CompatibleConfig struct {
	Endpoint        string `json:"endpoint"`
	Region          string `json:"region"`
	Bucket          string `json:"bucket"`
	AccessKeyID     string `json:"access_key_id"`
	SecretAccessKey string `json:"secret_access_key,omitempty"`
	Prefix          string `json:"prefix"`
	ProxyID         *int64 `json:"proxy_id,omitempty"`
	ProxyURL        string `json:"-"`
	ForcePathStyle  bool   `json:"force_path_style"`
}

func (c *S3CompatibleConfig) IsConfigured() bool {
	return c != nil && c.Bucket != "" && c.AccessKeyID != "" && c.SecretAccessKey != ""
}
