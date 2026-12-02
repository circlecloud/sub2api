package service

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"unicode/utf16"

	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func sandboxPPTXForTest(t *testing.T) []byte {
	return sandboxZIPForTest(t,
		sandboxZIPEntryForTest{"[Content_Types].xml", []byte(`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Override PartName="/ppt/presentation.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.presentation.main+xml"/></Types>`), 0},
		sandboxZIPEntryForTest{"_rels/.rels", []byte(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="ppt/presentation.xml"/></Relationships>`), 0},
		sandboxZIPEntryForTest{"ppt/presentation.xml", []byte(`<p:presentation xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"><p:sldIdLst/></p:presentation>`), 0},
	)
}

func sandboxPSDForTest() []byte {
	data := make([]byte, 43)
	copy(data, "8BPS")
	binary.BigEndian.PutUint16(data[4:6], 1)
	binary.BigEndian.PutUint16(data[12:14], 3)
	binary.BigEndian.PutUint32(data[14:18], 1)
	binary.BigEndian.PutUint32(data[18:22], 1)
	binary.BigEndian.PutUint16(data[22:24], 8)
	binary.BigEndian.PutUint16(data[24:26], 3)
	copy(data[40:], []byte{10, 20, 30})
	return data
}

func sandboxPPTForTest() []byte {
	const sectorSize = 512
	data := make([]byte, 11*sectorSize)
	copy(data, []byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1})
	binary.LittleEndian.PutUint16(data[24:26], 0x3e)
	binary.LittleEndian.PutUint16(data[26:28], 3)
	binary.LittleEndian.PutUint16(data[28:30], 0xfffe)
	binary.LittleEndian.PutUint16(data[30:32], 9)
	binary.LittleEndian.PutUint16(data[32:34], 6)
	binary.LittleEndian.PutUint32(data[44:48], 1)
	binary.LittleEndian.PutUint32(data[48:52], 0)
	binary.LittleEndian.PutUint32(data[56:60], 4096)
	binary.LittleEndian.PutUint32(data[60:64], 0xfffffffe)
	binary.LittleEndian.PutUint32(data[68:72], 0xfffffffe)
	for offset := 76; offset < 512; offset += 4 {
		binary.LittleEndian.PutUint32(data[offset:offset+4], 0xffffffff)
	}
	binary.LittleEndian.PutUint32(data[76:80], 9)
	writeEntry := func(entry []byte, name string, kind byte, start uint32, size uint64) {
		for i, r := range utf16.Encode([]rune(name)) {
			binary.LittleEndian.PutUint16(entry[i*2:i*2+2], r)
		}
		binary.LittleEndian.PutUint16(entry[64:66], uint16((len(name)+1)*2))
		entry[66], entry[67] = kind, 1
		for offset := 68; offset <= 76; offset += 4 {
			binary.LittleEndian.PutUint32(entry[offset:offset+4], 0xffffffff)
		}
		binary.LittleEndian.PutUint32(entry[116:120], start)
		binary.LittleEndian.PutUint64(entry[120:128], size)
	}
	writeEntry(data[512:640], "Root Entry", 5, 0xfffffffe, 0)
	binary.LittleEndian.PutUint32(data[512+76:512+80], 1)
	writeEntry(data[640:768], "PowerPoint Document", 2, 1, 4096)
	binary.LittleEndian.PutUint16(data[1024:1026], 0x0f)
	binary.LittleEndian.PutUint16(data[1026:1028], 1000)
	binary.LittleEndian.PutUint32(data[1028:1032], 4088)
	fat := data[10*sectorSize:]
	for offset := 0; offset < len(fat); offset += 4 {
		binary.LittleEndian.PutUint32(fat[offset:offset+4], 0xffffffff)
	}
	binary.LittleEndian.PutUint32(fat[:4], 0xfffffffe)
	for id := 1; id <= 7; id++ {
		binary.LittleEndian.PutUint32(fat[id*4:id*4+4], uint32(id+1))
	}
	binary.LittleEndian.PutUint32(fat[8*4:8*4+4], 0xfffffffe)
	binary.LittleEndian.PutUint32(fat[9*4:9*4+4], 0xfffffffd)
	return data
}

func withSandboxDownloaderServerForTest(t *testing.T, server *httptest.Server) {
	t.Helper()
	previous := openAIWebSandboxDownloaderFactory
	openAIWebSandboxDownloaderFactory = func(client *req.Client, headers http.Header, budget *openAIWebSandboxBudget) *openAIWebSandboxDownloader {
		d := newOpenAIWebSandboxDownloader(client, headers, budget)
		d.origin = server.URL
		d.accountHTTP.Transport = server.Client().Transport
		d.validateTarget = func(context.Context, *url.URL) error { return nil }
		return d
	}
	t.Cleanup(func() { openAIWebSandboxDownloaderFactory = previous })
}

func TestOpenAIWebSandboxEditablePrimaryAndZIPFormats(t *testing.T) {
	for _, test := range []struct {
		kind    EditableFileTaskKind
		name    string
		payload []byte
		suffix  string
	}{
		{EditableFileTaskKindPPT, "result.pptx", sandboxPPTXForTest(t), ".pptx"},
		{EditableFileTaskKindPPT, "result.ppt", sandboxPPTForTest(), ".ppt"},
		{EditableFileTaskKindPSD, "result.psd", sandboxPSDForTest(), ".psd"},
	} {
		t.Run(test.name, func(t *testing.T) {
			budget := newOpenAIWebSandboxBudget(context.Background())
			suffix, err := validateOpenAIWebEditableFilePrimary(context.Background(), test.kind, test.name, test.payload, budget)
			require.NoError(t, err)
			require.Equal(t, test.suffix, suffix)
			bundle := sandboxZIPForTest(t, sandboxZIPEntryForTest{"editable/" + test.name, test.payload, 0}, sandboxZIPEntryForTest{"readme.txt", []byte("fixture"), 0})
			require.NoError(t, validateOpenAIWebEditableFileZIP(context.Background(), test.kind, bundle, budget))
		})
	}
}

func TestOpenAIWebSandboxEditableCandidatesRejectMismatchedStreamConversation(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		tracker := newOpenAIWebSandboxTracker("user")
		message := sandboxMessageForTest("output", "assistant", "sandbox:/mnt/data/deck.pptx sandbox:/mnt/data/deck.zip")
		if legacy {
			message["content"] = map[string]any{"content_type": "text", "parts": []any{map[string]any{"asset_pointer": "file-service://primary", "name": "deck.pptx"}, map[string]any{"asset_pointer": "file-service://zip", "name": "deck.zip"}}}
		}
		sandboxObserveForTest(t, tracker, map[string]any{"conversation_id": "conversation-a", "message": message})
		primary, bundle, err := pollOpenAIWebEditableFileCandidates(context.Background(), nil, "conversation-b", "user", EditableFileTaskKindPPT, tracker)
		require.ErrorContains(t, err, "invalid_reference")
		require.Empty(t, primary.identity())
		require.Empty(t, bundle.identity())
	}
}

func TestOpenAIWebSandboxEditableFilesRejectWrongStructure(t *testing.T) {
	for _, test := range []struct {
		kind    EditableFileTaskKind
		name    string
		payload []byte
	}{
		{EditableFileTaskKindPPT, "result.pptx", []byte("PPTX_BYTES_FROM_DOWNLOAD")},
		{EditableFileTaskKindPPT, "result.pptx", sandboxPSDForTest()},
		{EditableFileTaskKindPPT, "result.pptx", sandboxPPTForTest()},
		{EditableFileTaskKindPPT, "result.pptx", sandboxZIPForTest(t, sandboxZIPEntryForTest{"word/document.xml", []byte("word"), 0})},
		{EditableFileTaskKindPPT, "../result.pptx", sandboxPPTXForTest(t)},
		{EditableFileTaskKindPSD, "result.psd", sandboxPPTXForTest(t)},
		{EditableFileTaskKindPSD, "result.psd", sandboxPSDForTest()[:41]},
		{EditableFileTaskKindPSD, "result.png", sandboxPSDForTest()},
	} {
		_, err := validateOpenAIWebEditableFilePrimary(context.Background(), test.kind, test.name, test.payload, newOpenAIWebSandboxBudget(context.Background()))
		require.Error(t, err, test.name)
	}
	badPPT := sandboxPPTForTest()
	binary.LittleEndian.PutUint32(badPPT[48:52], 0xfffffff0)
	require.Error(t, validateOpenAIWebPPT(context.Background(), badPPT))
	for _, payload := range [][]byte{[]byte("ZIP_BYTES_FROM_DOWNLOAD"), sandboxZIPForTest(t, sandboxZIPEntryForTest{"result.pptx", []byte("fake pptx"), 0}), sandboxZIPForTest(t, sandboxZIPEntryForTest{"image.png", sandboxPNGForTest(t), 0}), sandboxZIPForTest(t, sandboxZIPEntryForTest{"../result.pptx", sandboxPPTXForTest(t), 0})} {
		require.Error(t, validateOpenAIWebEditableFileZIP(context.Background(), EditableFileTaskKindPPT, payload, newOpenAIWebSandboxBudget(context.Background())))
	}
}

func TestOpenAIWebSandboxPPTDirectoryCanSpanSectors(t *testing.T) {
	payload := append(sandboxPPTForTest(), make([]byte, 512)...)
	copy(payload[11*512:11*512+128], payload[640:768])
	clear(payload[640:768])
	binary.LittleEndian.PutUint32(payload[512+76:512+80], 4)
	binary.LittleEndian.PutUint32(payload[10*512:10*512+4], 10)
	binary.LittleEndian.PutUint32(payload[10*512+40:10*512+44], 0xfffffffe)
	extension, err := validateOpenAIWebEditableFilePrimary(context.Background(), EditableFileTaskKindPPT, "result.ppt", payload, newOpenAIWebSandboxBudget(context.Background()))
	require.NoError(t, err)
	require.Equal(t, ".ppt", extension)
}

func TestOpenAIWebSandboxEditableFileContainerBoundaries(t *testing.T) {
	empty := sandboxPPTXForTest(t)
	require.NoError(t, validateOpenAIWebPPTX(empty, newOpenAIWebSandboxBudget(context.Background())))
	reader, err := zip.NewReader(bytes.NewReader(empty), int64(len(empty)))
	require.NoError(t, err)
	for _, brokenPart := range []string{"[Content_Types].xml", "_rels/.rels", "ppt/presentation.xml"} {
		var entries []sandboxZIPEntryForTest
		for _, file := range reader.File {
			stream, err := file.Open()
			require.NoError(t, err)
			data, err := io.ReadAll(stream)
			require.NoError(t, err)
			require.NoError(t, stream.Close())
			if file.Name == brokenPart {
				data = []byte("<broken")
			}
			entries = append(entries, sandboxZIPEntryForTest{file.Name, data, 0})
		}
		require.Error(t, validateOpenAIWebPPTX(sandboxZIPForTest(t, entries...), newOpenAIWebSandboxBudget(context.Background())))
	}
	brokenPSD := sandboxPSDForTest()
	binary.BigEndian.PutUint32(brokenPSD[26:30], 0xfffffff0)
	require.Error(t, validateOpenAIWebPSD(context.Background(), brokenPSD, newOpenAIWebSandboxBudget(context.Background())))
}

func TestOpenAIWebSandboxEditableCandidatesPreferLegacyAndRequirePair(t *testing.T) {
	message := sandboxMessageForTest("output", "tool", "")
	message["content"] = map[string]any{"content_type": "text", "parts": []any{
		map[string]any{"asset_pointer": "file-service://primary", "name": "deck.pptx"},
		map[string]any{"asset_pointer": "sediment://bundle", "name": "deck.zip"},
		"sandbox:/mnt/data/sandbox.pptx sandbox:/mnt/data/sandbox.zip",
	}}
	candidates := collectOpenAIWebEditableFileCandidates([]map[string]any{message}, "conversation")
	primary, bundle, err := selectOpenAIWebEditableFileCandidates(EditableFileTaskKindPPT, candidates)
	require.NoError(t, err)
	require.Equal(t, "file-service://primary", primary.Pointer.Pointer)
	require.Equal(t, "sediment://bundle", bundle.Pointer.Pointer)
	_, _, err = selectOpenAIWebEditableFileCandidates(EditableFileTaskKindPSD, candidates)
	require.ErrorContains(t, err, "missing_primary_or_zip")
	_, _, err = selectOpenAIWebEditableFileCandidates(EditableFileTaskKindPPT, candidates[:1])
	require.ErrorContains(t, err, "missing_primary_or_zip")
}

func TestOpenAIWebSandboxEditableTaskDelivery(t *testing.T) {
	for _, test := range []struct {
		name       string
		kind       EditableFileTaskKind
		primary    []byte
		corruptZIP bool
		detailOnly bool
	}{
		{"pptx", EditableFileTaskKindPPT, sandboxPPTXForTest(t), false, false},
		{"ppt", EditableFileTaskKindPPT, sandboxPPTForTest(), false, false},
		{"psd", EditableFileTaskKindPSD, sandboxPSDForTest(), false, false},
		{"pptx-bad-zip", EditableFileTaskKindPPT, sandboxPPTXForTest(t), true, false},
		{"pptx-detail", EditableFileTaskKindPPT, sandboxPPTXForTest(t), false, true},
		{"psd-detail", EditableFileTaskKindPSD, sandboxPSDForTest(), false, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			resetEditableFileTaskStoreRecoveryForTest()
			dataDir := t.TempDir()
			extension := ".pptx"
			if test.name == "ppt" {
				extension = ".ppt"
			}
			if test.kind == EditableFileTaskKindPSD {
				extension = ".psd"
			}
			bundle := sandboxZIPForTest(t, sandboxZIPEntryForTest{"result" + extension, test.primary, 0})
			if test.corruptZIP {
				bundle = sandboxZIPForTest(t, sandboxZIPEntryForTest{"../result.pptx", test.primary, 0})
			}
			var server *httptest.Server
			var conversationPosts atomic.Int32
			var submittedUserID atomic.Value
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/", "/backend-api/conversation/init":
					writeOpenAIWebBackendValidBootstrapForTest(w)
				case "/backend-api/sentinel/chat-requirements/prepare":
					writeOpenAIWebBackendChatRequirementsPrepareForTest(t, w, r, "prepare-sandbox")
				case "/backend-api/sentinel/chat-requirements/finalize":
					writeOpenAIWebBackendChatRequirementsFinalizeForTest(t, w, r, "prepare-sandbox", "chat-token")
				case "/backend-api/f/conversation/prepare":
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"conduit_token":"conduit"}`))
				case "/backend-api/f/conversation":
					conversationPosts.Add(1)
					var payload map[string]any
					require.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
					userID := openAIWebEditableFileUserMessageID(payload)
					submittedUserID.Store(userID)
					message := sandboxMessageForTest("output", "assistant", "sandbox:/mnt/data/result"+extension+" sandbox:/mnt/data/result.zip")
					if test.detailOnly {
						message = sandboxMessageForTest("pending", "assistant", "exporting")
					}
					event, _ := json.Marshal(map[string]any{"conversation_id": "sandbox-conversation", "parent_id": userID, "message": message})
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = w.Write(append(append([]byte("data: "), event...), []byte("\n\ndata: [DONE]\n\n")...))
				case "/backend-api/conversation/sandbox-conversation":
					message := sandboxMessageForTest("output", "assistant", "sandbox:/mnt/data/result"+extension+" sandbox:/mnt/data/result.zip")
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write(sandboxDocumentForTest(t, "sandbox-conversation", submittedUserID.Load().(string), message))
				case "/backend-api/conversation/sandbox-conversation/interpreter/download":
					require.Equal(t, "output", r.URL.Query().Get("message_id"))
					name := filepath.Base(r.URL.Query().Get("sandbox_path"))
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(map[string]any{"download_url": server.URL + "/backend-api/estuary/content?name=" + url.QueryEscape(name)})
				case "/backend-api/estuary/content":
					if r.URL.Query().Get("name") == "result.zip" {
						_, _ = w.Write(bundle)
					} else {
						_, _ = w.Write(test.primary)
					}
				default:
					t.Errorf("unexpected fixture request: %s", r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			withOpenAIWebBackendTestURLs(t, server)
			withOpenAIWebBackendAPIClientFactory(t, func(string) (*req.Client, error) { return req.C(), nil })
			withSandboxDownloaderServerForTest(t, server)
			groupID := int64(998)
			svc, _ := newOpenAIWebBackendServiceWithSchedulerForTest(Account{ID: 2001, Platform: PlatformOpenAI, Type: AccountTypeWeb, Status: StatusActive, Schedulable: true, GroupIDs: []int64{groupID}, Credentials: map[string]any{openAILoginCredentialAccessTokenKey: "fixture-account"}})
			result, err := svc.GenerateOpenAIEditableFile(context.Background(), dataDir, test.kind, OpenAIEditableFileGenerationInput{GroupID: &groupID, OwnerID: "owner-a", Prompt: "editable fixture", Base64Images: []string{"aW1hZ2U="}})
			require.NoError(t, err)
			status := EditableFileTaskStatusSuccess
			if test.corruptZIP {
				status = EditableFileTaskStatusError
			}
			completed := waitEditableFileTaskStatusForTest(t, dataDir, "owner-a", result.Task.ID, status)
			require.Equal(t, int32(1), conversationPosts.Load())
			if test.corruptZIP {
				require.Nil(t, completed.Result)
				_, err := os.Stat(filepath.Join(dataDir, "files", string(test.kind), result.Task.ID))
				require.True(t, os.IsNotExist(err))
				return
			}
			require.Equal(t, "sandbox-conversation", completed.Result.ConversationID)
			require.Contains(t, completed.Result.PrimaryURL, "result"+extension)
			require.Contains(t, completed.Result.ZipURL, "result.zip")
			tasks, missing, err := svc.ListEditableFileTasks(context.Background(), dataDir, "other-owner", []string{result.Task.ID})
			require.NoError(t, err)
			require.Empty(t, tasks)
			require.Equal(t, []string{result.Task.ID}, missing)
			fullPath, err := ResolveEditableFileDownloadPath(dataDir, completed.Result.PrimaryURL)
			require.NoError(t, err)
			actual, err := os.ReadFile(fullPath)
			require.NoError(t, err)
			require.True(t, bytes.Equal(test.primary, actual))
			_, err = ResolveEditableFileDownloadPath(dataDir, "ppt/unregistered/result.pptx")
			require.Error(t, err)
		})
	}
}

func TestOpenAIWebSandboxEditableDownloadsRejectCrossTaskTraversal(t *testing.T) {
	resetEditableFileTaskStoreRecoveryForTest()
	dataDir := t.TempDir()
	relative, err := NewEditableFileArtifactStore(dataDir).Write(context.Background(), EditableFileTaskKindPPT, "task-b", "result.pptx", sandboxPPTXForTest(t))
	require.NoError(t, err)
	require.NoError(t, NewEditableFileTaskStore(dataDir).Upsert(context.Background(), EditableFileTask{ID: "task-b", OwnerID: "owner-b", Kind: EditableFileTaskKindPPT, Status: EditableFileTaskStatusSuccess, Result: &EditableFileTaskResult{PrimaryURL: "/files/" + relative}}))
	_, err = ResolveEditableFileDownloadPath(dataDir, relative)
	require.NoError(t, err)
	for _, request := range []string{"ppt/task-a/../task-b/result.pptx", "ppt/task-a/%2e%2e/task-b/result.pptx", "ppt/task-a/%252e%252e/task-b/result.pptx", "ppt//task-b/result.pptx", "ppt/task-b/./result.pptx", "ppt/task-b/result.pptx?private=yes", "ppt/task-b/result.pptx\x00", "ppt\\task-b\\result.pptx"} {
		_, err := ResolveEditableFileDownloadPath(dataDir, request)
		require.Error(t, err, request)
	}
}

func sandboxEditableDetailForTest(t *testing.T, conversationID, userID, primaryPointer, primaryName, zipPointer string) []byte {
	message := sandboxMessageForTest("output", "tool", "")
	message["content"] = map[string]any{"content_type": "text", "parts": []any{map[string]any{"asset_pointer": primaryPointer, "name": primaryName}, map[string]any{"asset_pointer": zipPointer, "name": "result.zip"}}}
	return sandboxDocumentForTest(t, conversationID, userID, message)
}

func sandboxUserIDFromRequestForTest(body []byte) string {
	return gjson.GetBytes(body, "messages.0.id").String()
}
