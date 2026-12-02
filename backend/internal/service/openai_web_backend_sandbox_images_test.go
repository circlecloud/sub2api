package service

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/png"
	"io/fs"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

type sandboxZIPEntryForTest struct {
	Name string
	Data []byte
	Mode fs.FileMode
}

func sandboxPNGForTest(t *testing.T) []byte {
	t.Helper()
	var result bytes.Buffer
	require.NoError(t, png.Encode(&result, image.NewNRGBA(image.Rect(0, 0, 3, 2))))
	return result.Bytes()
}

func sandboxZIPForTest(t *testing.T, entries ...sandboxZIPEntryForTest) []byte {
	t.Helper()
	var result bytes.Buffer
	writer := zip.NewWriter(&result)
	for _, entry := range entries {
		header := &zip.FileHeader{Name: entry.Name, Method: zip.Store}
		if entry.Mode != 0 {
			header.SetMode(entry.Mode)
		}
		part, err := writer.CreateHeader(header)
		require.NoError(t, err)
		_, err = part.Write(entry.Data)
		require.NoError(t, err)
	}
	require.NoError(t, writer.Close())
	return result.Bytes()
}

func TestOpenAIWebSandboxZIPImageValidationAndStableOrder(t *testing.T) {
	png := sandboxPNGForTest(t)
	payload := sandboxZIPForTest(t, sandboxZIPEntryForTest{"gallery/b.png", png, 0}, sandboxZIPEntryForTest{"gallery/a.png", png, 0}, sandboxZIPEntryForTest{"readme.txt", []byte("readme"), 0}, sandboxZIPEntryForTest{"nested.zip", []byte("not recursively opened"), 0})
	budget := newOpenAIWebSandboxBudget(context.Background())
	images, err := budget.UnpackImages(payload, "images.zip")
	require.NoError(t, err)
	require.Len(t, images, 2)
	require.Equal(t, "a.png", images[0].Filename)
	require.Equal(t, "b.png", images[1].Filename)
	require.Equal(t, "image/png", images[0].MIMEType)
	require.Equal(t, png, images[0].Data)
	require.Equal(t, 12, int(budget.Pixels))
	_, err = budget.UnpackImages([]byte("fake image"), "image.png")
	require.ErrorContains(t, err, "invalid_image")
}

func TestOpenAIWebSandboxZIPRejectsUnsafeMembersAndCorruption(t *testing.T) {
	png := sandboxPNGForTest(t)
	for _, name := range []string{"../x.png", "/absolute.png", "a/../../x.png", "a\\b.png", "C:/drive.png", "a//b.png", "a/./b.png", "a/%2e%2e/x.png"} {
		payload := sandboxZIPForTest(t, sandboxZIPEntryForTest{"good.png", png, 0}, sandboxZIPEntryForTest{name, png, 0})
		images, err := newOpenAIWebSandboxBudget(context.Background()).UnpackImages(payload, "images.zip")
		require.ErrorContains(t, err, "unsafe_archive", name)
		require.Empty(t, images)
	}
	for _, mode := range []fs.FileMode{fs.ModeSymlink | 0777, fs.ModeNamedPipe | 0600, fs.ModeDevice | 0600} {
		payload := sandboxZIPForTest(t, sandboxZIPEntryForTest{"link.png", []byte("target"), mode})
		_, err := newOpenAIWebSandboxBudget(context.Background()).UnpackImages(payload, "images.zip")
		require.ErrorContains(t, err, "unsafe_archive")
	}
	encrypted := sandboxZIPForTest(t, sandboxZIPEntryForTest{"image.png", png, 0})
	binary.LittleEndian.PutUint16(encrypted[6:8], binary.LittleEndian.Uint16(encrypted[6:8])|1)
	central := bytes.Index(encrypted, []byte("PK\x01\x02"))
	binary.LittleEndian.PutUint16(encrypted[central+8:central+10], binary.LittleEndian.Uint16(encrypted[central+8:central+10])|1)
	_, err := newOpenAIWebSandboxBudget(context.Background()).UnpackImages(encrypted, "images.zip")
	require.ErrorContains(t, err, "encrypted_archive")
	corrupt := sandboxZIPForTest(t, sandboxZIPEntryForTest{"readme.txt", []byte("readme fixture"), 0}, sandboxZIPEntryForTest{"image.png", png, 0})
	corrupt[bytes.Index(corrupt, []byte("readme fixture"))] ^= 1
	images, err := newOpenAIWebSandboxBudget(context.Background()).UnpackImages(corrupt, "images.zip")
	require.ErrorContains(t, err, "invalid_archive")
	require.Empty(t, images)
}

func TestOpenAIWebSandboxZIPPreflightsDirectoryAndLocalHeaders(t *testing.T) {
	payload := sandboxZIPForTest(t, sandboxZIPEntryForTest{"image.png", sandboxPNGForTest(t), 0})
	localEncrypted := append([]byte(nil), payload...)
	binary.LittleEndian.PutUint16(localEncrypted[6:8], binary.LittleEndian.Uint16(localEncrypted[6:8])|1)
	_, err := newOpenAIWebSandboxBudget(context.Background()).UnpackImages(localEncrypted, "images.zip")
	require.ErrorContains(t, err, "encrypted_archive")
	tooMany := append([]byte(nil), payload...)
	end := bytes.LastIndex(tooMany, []byte("PK\x05\x06"))
	binary.LittleEndian.PutUint16(tooMany[end+8:end+10], 65535)
	binary.LittleEndian.PutUint16(tooMany[end+10:end+12], 65535)
	_, err = newOpenAIWebSandboxBudget(context.Background()).UnpackImages(tooMany, "images.zip")
	require.ErrorContains(t, err, "entry_count_limit")
	inconsistent := append([]byte(nil), payload...)
	binary.LittleEndian.PutUint16(inconsistent[end+8:end+10], 0)
	binary.LittleEndian.PutUint16(inconsistent[end+10:end+12], 0)
	_, err = newOpenAIWebSandboxBudget(context.Background()).UnpackImages(inconsistent, "images.zip")
	require.ErrorContains(t, err, "invalid_archive")
}

func TestOpenAIWebSandboxZIPBindsRealHeaderDespiteFakeHeaderInExtra(t *testing.T) {
	const name = "image.png"
	extra := make([]byte, 4+30+len(name))
	binary.LittleEndian.PutUint16(extra[:2], 0x9999)
	binary.LittleEndian.PutUint16(extra[2:4], uint16(len(extra)-4))
	var output bytes.Buffer
	writer := zip.NewWriter(&output)
	part, err := writer.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store, Extra: extra})
	require.NoError(t, err)
	_, err = part.Write(sandboxPNGForTest(t))
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	payload := output.Bytes()
	fakeOffset := 30 + len(name) + 4
	copy(payload[fakeOffset:fakeOffset+30], payload[:30])
	binary.LittleEndian.PutUint16(payload[fakeOffset+28:fakeOffset+30], 0)
	copy(payload[fakeOffset+30:fakeOffset+30+len(name)], name)
	// The central flags and fake header are benign; the actual header is not.
	binary.LittleEndian.PutUint16(payload[6:8], binary.LittleEndian.Uint16(payload[6:8])|1)
	images, err := newOpenAIWebSandboxBudget(context.Background()).UnpackImages(payload, "images.zip")
	require.ErrorContains(t, err, "encrypted_archive")
	require.Empty(t, images)
}

func TestOpenAIWebSandboxZIP64UsesTheSameBudgets(t *testing.T) {
	payload := sandboxZIPForTest(t, sandboxZIPEntryForTest{"image.png", sandboxPNGForTest(t), 0})
	end := bytes.LastIndex(payload, []byte("PK\x05\x06"))
	header := append([]byte(nil), payload[end:]...)
	record := make([]byte, 56)
	copy(record, []byte("PK\x06\x06"))
	binary.LittleEndian.PutUint64(record[4:12], 44)
	binary.LittleEndian.PutUint16(record[12:14], 45)
	binary.LittleEndian.PutUint16(record[14:16], 45)
	binary.LittleEndian.PutUint64(record[24:32], 1)
	binary.LittleEndian.PutUint64(record[32:40], 1)
	binary.LittleEndian.PutUint64(record[40:48], uint64(binary.LittleEndian.Uint32(header[12:16])))
	binary.LittleEndian.PutUint64(record[48:56], uint64(binary.LittleEndian.Uint32(header[16:20])))
	locator := make([]byte, 20)
	copy(locator, []byte("PK\x06\x07"))
	binary.LittleEndian.PutUint64(locator[8:16], uint64(end))
	binary.LittleEndian.PutUint32(locator[16:20], 1)
	binary.LittleEndian.PutUint16(header[8:10], 65535)
	binary.LittleEndian.PutUint16(header[10:12], 65535)
	binary.LittleEndian.PutUint32(header[12:16], 0xffffffff)
	binary.LittleEndian.PutUint32(header[16:20], 0xffffffff)
	zip64 := append(append(append(append([]byte(nil), payload[:end]...), record...), locator...), header...)
	images, err := newOpenAIWebSandboxBudget(context.Background()).UnpackImages(zip64, "images.zip")
	require.NoError(t, err)
	require.Len(t, images, 1)
	binary.LittleEndian.PutUint64(zip64[end+24:end+32], 129)
	binary.LittleEndian.PutUint64(zip64[end+32:end+40], 129)
	_, err = newOpenAIWebSandboxBudget(context.Background()).UnpackImages(zip64, "images.zip")
	require.ErrorContains(t, err, "entry_count_limit")
}

func TestOpenAIWebSandboxZIPBudgets(t *testing.T) {
	png := sandboxPNGForTest(t)
	for _, test := range []struct {
		name    string
		limit   func(*openAIWebSandboxLimits)
		entries []sandboxZIPEntryForTest
		reason  string
	}{
		{"entry count", func(l *openAIWebSandboxLimits) { l.Entries = 1 }, []sandboxZIPEntryForTest{{"a.txt", []byte("a"), 0}, {"b.txt", []byte("b"), 0}}, "entry_count_limit"},
		{"entry bytes", func(l *openAIWebSandboxLimits) { l.EntryBytes = 2 }, []sandboxZIPEntryForTest{{"a.txt", []byte("abc"), 0}}, "entry_limit"},
		{"expanded bytes", func(l *openAIWebSandboxLimits) { l.ExpandedBytes = 3 }, []sandboxZIPEntryForTest{{"a.txt", []byte("aa"), 0}, {"b.txt", []byte("bb"), 0}}, "expanded_limit"},
		{"image count", func(l *openAIWebSandboxLimits) { l.Images = 1 }, []sandboxZIPEntryForTest{{"a.png", png, 0}, {"b.png", png, 0}}, "image_limit"},
		{"image pixels", func(l *openAIWebSandboxLimits) { l.Pixels = 5 }, []sandboxZIPEntryForTest{{"a.png", png, 0}}, "pixel_limit"},
		{"total pixels", func(l *openAIWebSandboxLimits) { l.TotalPixels = 10 }, []sandboxZIPEntryForTest{{"a.png", png, 0}, {"b.png", png, 0}}, "pixel_limit"},
	} {
		t.Run(test.name, func(t *testing.T) {
			budget := newOpenAIWebSandboxBudget(context.Background())
			test.limit(&budget.Limits)
			images, err := budget.UnpackImages(sandboxZIPForTest(t, test.entries...), "images.zip")
			require.ErrorContains(t, err, test.reason)
			require.Empty(t, images)
		})
	}
	for _, test := range []struct {
		payload []byte
		reason  string
	}{
		{sandboxZIPForTest(t), "empty_archive"},
		{[]byte("not a zip"), "invalid_archive"},
		{sandboxZIPForTest(t, sandboxZIPEntryForTest{"readme.txt", []byte("readme"), 0}), "no_images"},
		{sandboxZIPForTest(t, sandboxZIPEntryForTest{"a.png", png, 0}, sandboxZIPEntryForTest{"b.png", []byte("not png"), 0}), "invalid_image"},
	} {
		images, err := newOpenAIWebSandboxBudget(context.Background()).UnpackImages(test.payload, "images.zip")
		require.ErrorContains(t, err, test.reason)
		require.Empty(t, images)
	}
}

func TestOpenAIWebSandboxFailedZIPPreservesIndependentImage(t *testing.T) {
	png := sandboxPNGForTest(t)
	badZIP := sandboxZIPForTest(t, sandboxZIPEntryForTest{"a.png", png, 0}, sandboxZIPEntryForTest{"b.png", []byte("invalid"), 0})
	d := sandboxDownloaderForTest(context.Background(), func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/interpreter/download") {
			name := r.URL.Query().Get("sandbox_path")
			if strings.HasSuffix(name, ".zip") {
				return sandboxResponseForTest(200, []byte(`{"download_url":"https://files.oaiusercontent.com/archive"}`), ""), nil
			}
			return sandboxResponseForTest(200, []byte(`{"download_url":"https://files.oaiusercontent.com/image"}`), ""), nil
		}
		if r.URL.Path == "/image" {
			return sandboxResponseForTest(200, png, ""), nil
		}
		return sandboxResponseForTest(200, badZIP, ""), nil
	})
	defer d.close()
	images, err := d.downloadImagesUntil([]openAIWebSandboxReference{{"conversation", "message", "/mnt/data/image.png"}, {"conversation", "message", "/mnt/data/images.zip"}}, nil)
	require.ErrorContains(t, err, "invalid_image")
	require.Len(t, images, 1)
	require.Equal(t, "image.png", images[0].Filename)
	require.Equal(t, png, images[0].Data)
}

func TestOpenAIWebSandboxDownloadReferencesKeepLatestOwnerAndConversationScope(t *testing.T) {
	png := sandboxPNGForTest(t)
	var messageIDs []string
	d := sandboxDownloaderForTest(context.Background(), func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/interpreter/download") {
			messageIDs = append(messageIDs, r.URL.Query().Get("message_id"))
			return sandboxResponseForTest(200, []byte(`{"download_url":"https://files.oaiusercontent.com/image"}`), ""), nil
		}
		return sandboxResponseForTest(200, png, ""), nil
	})
	defer d.close()
	images, err := d.downloadImagesUntil([]openAIWebSandboxReference{{"conversation-a", "old", "/mnt/data/image.png"}, {"conversation-a", "latest", "/mnt/data/image.png"}, {"conversation-b", "other", "/mnt/data/image.png"}}, nil)
	require.NoError(t, err)
	require.Len(t, images, 2)
	require.Equal(t, []string{"latest", "other"}, messageIDs)
}

func TestOpenAIWebSandboxGIFKeepsValidatedFrameMetadata(t *testing.T) {
	payload := openAIImageSpecialFormatsGIF(t, 3)
	image, err := newOpenAIWebSandboxBudget(context.Background()).verifyImage(payload, "animation.gif")
	require.NoError(t, err)
	require.Equal(t, payload, image.Data)
	require.Equal(t, 3, image.FrameCount)
	require.Equal(t, []int{50, 60, 70}, image.FrameDurationsMS)
}

func TestOpenAIWebSandboxDownloadImagesCompletion(t *testing.T) {
	png := sandboxPNGForTest(t)
	badZIP := sandboxZIPForTest(t, sandboxZIPEntryForTest{"a.png", png, 0}, sandboxZIPEntryForTest{"b.png", []byte("invalid"), 0})
	for _, tc := range []struct {
		name      string
		target    int
		cancel    bool
		archive   bool
		wantBad   int
		wantItems int
		wantError bool
	}{
		{"target one", 1, false, false, 0, 1, false},
		{"target two preserves partial error", 2, false, false, 1, 1, true},
		{"default preserves partial error", 0, false, false, 1, 1, true},
		{"canceled completion", 1, true, false, 0, 1, true},
		{"archive batch stays atomic", 1, false, true, 0, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			badRequests := 0
			d := sandboxDownloaderForTest(ctx, func(r *http.Request) (*http.Response, error) {
				if strings.HasSuffix(r.URL.Path, "/interpreter/download") {
					name := "good"
					if strings.HasSuffix(r.URL.Query().Get("sandbox_path"), "bad.png") {
						name = "bad"
						badRequests++
					}
					return sandboxResponseForTest(200, []byte(`{"download_url":"https://files.oaiusercontent.com/`+name+`"}`), ""), nil
				}
				if r.URL.Path == "/bad" {
					return sandboxResponseForTest(503, nil, ""), nil
				}
				if tc.archive {
					return sandboxResponseForTest(200, badZIP, ""), nil
				}
				return sandboxResponseForTest(200, png, ""), nil
			})
			defer d.close()
			refs := []openAIWebSandboxReference{{"conversation", "message", "/mnt/data/good.png"}, {"conversation", "message", "/mnt/data/bad.png"}}
			if tc.archive {
				refs = []openAIWebSandboxReference{{"conversation", "message", "/mnt/data/good.zip"}}
			}
			var images []openAIWebSandboxImage
			var err error
			seen := 0
			if tc.target == 0 {
				images, err = d.downloadImagesUntil(refs, nil)
			} else {
				images, err = d.downloadImagesUntil(refs, func(batch []openAIWebSandboxImage) bool {
					seen += len(batch)
					if tc.cancel {
						cancel()
					}
					return seen >= tc.target
				})
			}
			require.Equal(t, tc.wantError, err != nil)
			require.Len(t, images, tc.wantItems)
			require.Equal(t, tc.wantBad, badRequests)
			if tc.cancel {
				require.ErrorIs(t, err, context.Canceled)
			}
			if tc.archive {
				require.Zero(t, seen)
				require.ErrorContains(t, err, "invalid_image")
			}
		})
	}
}

func TestOpenAIWebSandboxImageCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := newOpenAIWebSandboxBudget(ctx).UnpackImages(sandboxPNGForTest(t), "image.png")
	require.ErrorIs(t, err, context.Canceled)
}
