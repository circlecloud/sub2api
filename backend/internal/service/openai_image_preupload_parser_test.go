package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOpenAIImagePreuploadParserParseRefFromString(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
		ok   bool
	}{
		{
			name: "scheme ref",
			raw:  "sub2api-image-ref://imgref_source_123",
			want: "imgref_source_123",
			ok:   true,
		},
		{
			name: "trims surrounding space",
			raw:  " \n\tsub2api-image-ref://imgref_source_123 \t",
			want: "imgref_source_123",
			ok:   true,
		},
		{
			name: "rejects missing imgref prefix",
			raw:  "sub2api-image-ref://file-source-123",
		},
		{
			name: "rejects empty ref",
			raw:  "sub2api-image-ref://",
		},
		{
			name: "rejects bare imgref without scheme",
			raw:  "imgref_source_123",
		},
		{
			name: "rejects normal URL",
			raw:  "https://example.com/image.png",
		},
		{
			name: "rejects data URL",
			raw:  "data:image/png;base64,AAAA",
		},
		{
			name: "rejects base64",
			raw:  "iVBORw0KGgoAAAANSUhEUgAAAAEAAAAB",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parseOpenAIImagePreuploadRefFromString(tt.raw)
			require.Equal(t, tt.ok, ok)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestOpenAIImagePreuploadParserParseRefFromFileID(t *testing.T) {
	t.Run("accepts imgref file id", func(t *testing.T) {
		got, err := parseOpenAIImagePreuploadRefFromFileID("imgref_source_123")
		require.NoError(t, err)
		require.Equal(t, "imgref_source_123", got)
	})

	t.Run("trims surrounding space", func(t *testing.T) {
		got, err := parseOpenAIImagePreuploadRefFromFileID(" \timgref_source_123\n")
		require.NoError(t, err)
		require.Equal(t, "imgref_source_123", got)
	})

	t.Run("rejects empty file id", func(t *testing.T) {
		got, err := parseOpenAIImagePreuploadRefFromFileID(" \t\n")
		require.Error(t, err)
		require.Empty(t, got)
		require.ErrorContains(t, err, "file_id")
	})

	t.Run("rejects upstream file id", func(t *testing.T) {
		got, err := parseOpenAIImagePreuploadRefFromFileID("file-source-123")
		require.Error(t, err)
		require.Empty(t, got)
		require.ErrorContains(t, err, "upstream file_id is not supported")
	})

	t.Run("rejects other file id values", func(t *testing.T) {
		got, err := parseOpenAIImagePreuploadRefFromFileID("not-an-imgref")
		require.Error(t, err)
		require.Empty(t, got)
		require.ErrorContains(t, err, "upstream file_id is not supported")
	})
}
