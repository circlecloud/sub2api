package service

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"time"
)

type OpenAIImageProtocol string

const (
	OpenAIImageProtocolBackend         OpenAIImageProtocol = "backend"
	OpenAIImageProtocolResponses       OpenAIImageProtocol = "responses"
	OpenAIImageProtocolImages          OpenAIImageProtocol = "images"
	OpenAIImageProtocolChatCompletions OpenAIImageProtocol = "chat_completions"
	OpenAIImageProtocolFireFly         OpenAIImageProtocol = "firefly"
	OpenAIImageProtocolExcel           OpenAIImageProtocol = "excel_images"
)

type OpenAIImageStreamEndReason string

const (
	OpenAIImageStreamEndReasonCompleted          OpenAIImageStreamEndReason = "completed"
	OpenAIImageStreamEndReasonClientDisconnected OpenAIImageStreamEndReason = "client_disconnected"
	OpenAIImageStreamEndReasonUpstreamIncomplete OpenAIImageStreamEndReason = "upstream_incomplete"
	OpenAIImageStreamEndReasonUpstreamError      OpenAIImageStreamEndReason = "upstream_error"
)

type OpenAIImageTask struct {
	excelInputMediaCounts        *[2]int
	Downstream                   OpenAIImageProtocol
	Model                        string
	RequestModel                 string
	Prompt                       string
	decodedPrompt                string
	hasDecodedPrompt             bool
	promptBeforeClaritySuffix    string
	hasPromptBeforeClaritySuffix bool
	InputImageURLs               []string
	MaskImageURL                 string
	Uploads                      []OpenAIImagesUpload
	MaskUpload                   *OpenAIImagesUpload
	referenceInputs              []openAIReferenceInput
	Endpoint                     string
	ContentType                  string
	Size                         string
	originalSize                 *string
	imageUpscaleGroupID          *int64
	imageUpscaleOverride         *bool
	imageUpscaleSize             string
	imageUpscaleQuality          string
	imageUpscaleOriginal         bool
	imageUpscaleOptions          ImageUpscaleOptions
	imagePostProcessor           *openAIImagePostProcessor
	SizeTier                     string
	Quality                      string
	Complexity                   string
	FrameCount                   *int
	FrameDurationMS              *int
	SVG                          *OpenAIImagesSVGOptions
	svgPresent                   bool
	MarkupImageURL               string
	MarkupUpload                 *OpenAIImagesUpload
	// ReasoningEffortRequestModel is the inbound model used only for group policy matching.
	ReasoningEffortRequestModel  string
	originalQuality              *string
	originalQualitySource        string
	qualityPolicyValue           string
	qualityPolicyChanged         bool
	qualityOriginalNativeOptions bool

	Background        string
	OutputFormat      string
	Moderation        string
	InputFidelity     string
	Style             string
	OutputCompression *int
	PartialImages     *int
	// Preserve the downstream preview budget when adapters strip upstream options.
	downstreamPartialImages    *int
	imageUpstreamPartialImages *int
	N                          int
	ExplicitN                  bool
	Stream                     bool
	IncludeUsage               bool
	ResponseFormat             string
	ExplicitModel              bool
	ExplicitSize               bool
	HasMask                    bool
	HasNativeOptions           bool
	ImagesCapability           OpenAIImagesCapability
	Multipart                  bool
	Body                       []byte
	bodyHash                   string
	preuploadBinding           *OpenAIImagePreuploadBinding
	// forcedImageTool marks a task derived from a text request that forces
	// image_generation; Excel may then write it back as Chat Completions.
	forcedImageTool             bool
	referenceValuesNormalized   bool
	referenceNormalizationKey   string
	referenceNormalizationError error
	preuploadBindingGroupID     *int64
	fireFlyReferenceBlobs       []FireFlyReferenceBlob
	fireFlyReferenceBlobsKey    string
	fireFlyReferenceBytes       []fireFlyReferenceBytesCache
}

type fireFlyReferenceBytesCache struct {
	Key         string
	Data        []byte
	ContentType string
}

type OpenAIImageArtifact struct {
	sourceItemID      string
	sourceOutputIndex *int
	outputSize        string // Logging metadata; independent of token-estimation Width/Height.
	B64JSON           string
	URL               string
	PublicURL         string
	MIMEType          string
	OutputFormat      string
	RevisedPrompt     string
	FrameCount        int   `json:"frame_count,omitempty"`
	FrameDurationsMS  []int `json:"frame_durations_ms,omitempty"`
	// Width and Height are decoded from downloaded artifact bytes for usage accounting.
	Width  int `json:"-"`
	Height int `json:"-"`
}

// openAIImageUsagePresence records only fields declared by the upstream JSON.
type openAIImageUsagePresence struct {
	imageOutputInferred                                               bool
	invalid                                                           bool
	input, output, textInput, imageInput, imageOutput, imageCacheRead bool
	cacheRead, cacheWrite, textOutput, thinking                       bool
}

type OpenAIImageResult struct {
	measuredImageUsage            *OpenAIUsage
	webBackendTextImage           bool
	usagePresence                 openAIImageUsagePresence
	Images                        []OpenAIImageArtifact
	AssistantText                 string
	AssistantMessageID            string
	ResponseID                    string
	CreatedAt                     int64
	RequestID                     string
	Usage                         OpenAIUsage
	Model                         string
	UpstreamModel                 string
	BillingModel                  string
	UpstreamResponseModel         string
	UpstreamResponseModelConflict bool
	UpstreamProtocol              OpenAIImageProtocol
	UpstreamEndpoint              string
	ResponseHeaders               http.Header
	Duration                      time.Duration
	FirstTokenMs                  *int
	FirstByteMs                   *int
	StreamFirstEventMs            *int
	ImageCount                    int
	ImageInputCount               int
	FileInputCount                int
	ImageSize                     string
	ImageInputSize                string
	imageInputSizeCaptured        bool
	ImageOutputSize               string
	ImageOutputSizes              []string
	ImageTokenInputSizes          []string
	ImageTokenOutputSizes         []string
	ReasoningEffort               *string
	ZeroCostSSESnapshot           *OpenAIZeroCostSSESnapshot
	ResponsesFinalUsageCaptured   bool
	StreamCompleted               bool
	StreamIncomplete              bool
	ClientDisconnected            bool
	StreamEndReason               OpenAIImageStreamEndReason
	StreamedDirect                bool // true when SSE was piped directly to client
	UpstreamError                 bool // true when upstream returned an error event (e.g. response.failed / event:error)
	BillableFailure               bool // protocol failure with billable upstream usage; runtime-only
}

type OpenAIImageAccountSelector string

const (
	OpenAIImageAccountSelectorImages   OpenAIImageAccountSelector = "images"
	OpenAIImageAccountSelectorEndpoint OpenAIImageAccountSelector = "endpoint"
)

type OpenAIImageRoutePlan struct {
	Downstream                     OpenAIImageProtocol
	Upstream                       OpenAIImageProtocol
	SelectorKind                   OpenAIImageAccountSelector
	ImagesCapability               OpenAIImagesCapability
	EndpointCapability             OpenAIEndpointCapability
	APIKeyImagesEndpointCapability OpenAIEndpointCapability
	Transport                      OpenAIUpstreamTransport
	// Size resolution is account-local; an account-free preplan is not resolved.
	ImageSizeProfile        string
	ImageGenerationSizeTier string
	ImageSizeResolved       bool
	ImageRequestModel       string
	ImageMappedModel        string
	ImageDefaultMappedModel string
}

// OpenAIImageTaskRequestSize exposes the preserved request fact for diagnostics.
func OpenAIImageTaskRequestSize(task *OpenAIImageTask) string { return task.imageInputSize() }

func (task *OpenAIImageTask) imageInputSize() string {
	if task == nil {
		return ""
	}
	if task.originalSize != nil {
		return *task.originalSize
	}
	return strings.TrimSpace(task.Size)
}

// partialImageLimit applies only to public image protocols; Chat keeps its existing behavior.
func (task *OpenAIImageTask) partialImageLimit() int {
	if task == nil {
		return 0
	}
	if task.Downstream != OpenAIImageProtocolResponses && task.Downstream != OpenAIImageProtocolImages {
		return -1
	}
	value := task.downstreamPartialImages
	if value == nil {
		value = task.PartialImages
	}
	if value == nil || *value < 0 {
		return 0
	}
	return *value
}

func (task *OpenAIImageTask) normalize() {
	if task == nil {
		return
	}
	if task.downstreamPartialImages == nil {
		limit := task.partialImageLimit()
		task.downstreamPartialImages = &limit
	}
	task.Model = strings.TrimSpace(task.Model)
	task.RequestModel = strings.TrimSpace(task.RequestModel)
	task.Prompt = strings.TrimSpace(task.Prompt)
	task.Endpoint = strings.TrimSpace(task.Endpoint)
	task.ContentType = strings.TrimSpace(task.ContentType)
	task.Size = strings.TrimSpace(task.Size)
	task.Quality = strings.TrimSpace(task.Quality)
	task.Complexity = strings.TrimSpace(task.Complexity)
	task.MarkupImageURL = strings.TrimSpace(task.MarkupImageURL)
	task.Background = strings.TrimSpace(task.Background)
	task.OutputFormat = strings.TrimSpace(task.OutputFormat)
	task.Moderation = strings.TrimSpace(task.Moderation)
	task.InputFidelity = strings.TrimSpace(task.InputFidelity)
	task.Style = strings.TrimSpace(task.Style)
	task.MaskImageURL = strings.TrimSpace(task.MaskImageURL)
	task.ResponseFormat = strings.ToLower(strings.TrimSpace(task.ResponseFormat))
	if task.N <= 0 {
		task.N = 1
	}
	task.SizeTier = normalizeOpenAIImageSizeTier(task.imageInputSize())
	if imageUpscaleTierEdge(task.Size) > 0 {
		if task.originalSize == nil {
			size := task.Size
			task.originalSize = &size
		}
		task.Size = "auto"
	}
	if !task.HasMask && (task.MaskUpload != nil || task.MaskImageURL != "") {
		task.HasMask = true
	}
	if !task.HasNativeOptions && (task.Quality != "" || task.Background != "" || task.OutputFormat != "" || task.Moderation != "" || task.InputFidelity != "" || task.Style != "" || task.OutputCompression != nil || task.PartialImages != nil || task.Complexity != "" || task.FrameCount != nil || task.FrameDurationMS != nil || task.SVG != nil || task.MarkupImageURL != "" || task.MarkupUpload != nil) {
		task.HasNativeOptions = true
	}
	if task.bodyHash == "" {
		task.bodyHash = hashOpenAIImageBody(task.Body)
	}
}

func cloneOpenAIImageTask(task *OpenAIImageTask) *OpenAIImageTask {
	if task == nil {
		return nil
	}
	var originalSize *string
	if task.originalSize != nil {
		size := *task.originalSize
		originalSize = &size
	}
	var originalQuality *string
	if task.originalQuality != nil {
		quality := *task.originalQuality
		originalQuality = &quality
	}
	cloned := &OpenAIImageTask{
		originalSize:                 originalSize,
		imageUpscaleGroupID:          cloneOpenAIImageInt64Ptr(task.imageUpscaleGroupID),
		imageUpscaleOverride:         task.imageUpscaleOverride,
		imageUpscaleSize:             task.imageUpscaleSize,
		imageUpscaleQuality:          task.imageUpscaleQuality,
		imageUpscaleOriginal:         task.imageUpscaleOriginal,
		imageUpscaleOptions:          task.imageUpscaleOptions,
		imagePostProcessor:           task.imagePostProcessor,
		downstreamPartialImages:      cloneOpenAIImageIntPtr(task.downstreamPartialImages),
		imageUpstreamPartialImages:   cloneOpenAIImageIntPtr(task.imageUpstreamPartialImages),
		Downstream:                   task.Downstream,
		Model:                        task.Model,
		RequestModel:                 task.RequestModel,
		Prompt:                       task.Prompt,
		decodedPrompt:                task.decodedPrompt,
		hasDecodedPrompt:             task.hasDecodedPrompt,
		promptBeforeClaritySuffix:    task.promptBeforeClaritySuffix,
		hasPromptBeforeClaritySuffix: task.hasPromptBeforeClaritySuffix,
		InputImageURLs:               cloneOpenAIImageStringSlice(task.InputImageURLs),
		MaskImageURL:                 task.MaskImageURL,
		Uploads:                      cloneOpenAIImagesUploadSlice(task.Uploads),
		MaskUpload:                   cloneOpenAIImagesUploadPtr(task.MaskUpload),
		referenceInputs:              cloneOpenAIReferenceInputs(task.referenceInputs),
		Endpoint:                     task.Endpoint,
		ContentType:                  task.ContentType,
		Size:                         task.Size,
		SizeTier:                     task.SizeTier,
		Quality:                      task.Quality,
		Complexity:                   task.Complexity,
		FrameCount:                   cloneOpenAIImageIntPtr(task.FrameCount),
		FrameDurationMS:              cloneOpenAIImageIntPtr(task.FrameDurationMS),
		SVG:                          cloneOpenAIImagesSVGOptions(task.SVG),
		svgPresent:                   task.svgPresent,
		MarkupImageURL:               task.MarkupImageURL,
		MarkupUpload:                 cloneOpenAIImagesUploadPtr(task.MarkupUpload),
		ReasoningEffortRequestModel:  task.ReasoningEffortRequestModel,
		originalQuality:              originalQuality,
		originalQualitySource:        task.originalQualitySource,
		qualityPolicyValue:           task.qualityPolicyValue,
		qualityPolicyChanged:         task.qualityPolicyChanged,
		qualityOriginalNativeOptions: task.qualityOriginalNativeOptions,
		Background:                   task.Background,
		OutputFormat:                 task.OutputFormat,
		Moderation:                   task.Moderation,
		InputFidelity:                task.InputFidelity,
		Style:                        task.Style,
		OutputCompression:            cloneOpenAIImageIntPtr(task.OutputCompression),
		PartialImages:                cloneOpenAIImageIntPtr(task.PartialImages),
		N:                            task.N,
		ExplicitN:                    task.ExplicitN,
		Stream:                       task.Stream,
		IncludeUsage:                 task.IncludeUsage,
		ResponseFormat:               task.ResponseFormat,
		ExplicitModel:                task.ExplicitModel,
		ExplicitSize:                 task.ExplicitSize,
		HasMask:                      task.HasMask,
		HasNativeOptions:             task.HasNativeOptions,
		ImagesCapability:             task.ImagesCapability,
		Multipart:                    task.Multipart,
		Body:                         cloneOpenAIImageBytes(task.Body),
		bodyHash:                     task.bodyHash,
		preuploadBinding:             cloneOpenAIImagePreuploadBinding(task.preuploadBinding),
		forcedImageTool:              task.forcedImageTool,
		referenceValuesNormalized:    false,

		preuploadBindingGroupID:  cloneOpenAIImageInt64Ptr(task.preuploadBindingGroupID),
		fireFlyReferenceBlobs:    cloneFireFlyReferenceBlobs(task.fireFlyReferenceBlobs),
		fireFlyReferenceBlobsKey: task.fireFlyReferenceBlobsKey,
		fireFlyReferenceBytes:    cloneFireFlyReferenceBytesCache(task.fireFlyReferenceBytes),
	}
	if task.excelInputMediaCounts != nil {
		counts := *task.excelInputMediaCounts
		cloned.excelInputMediaCounts = &counts
	}
	cloned.imageUpscaleOptions.OutputCompression = cloneOpenAIImageIntPtr(task.imageUpscaleOptions.OutputCompression)
	cloned.normalize()
	if err := normalizeOpenAIImageTaskReferenceValues(cloned); err != nil {
		cloned.referenceNormalizationError = err
	}
	return cloned
}

func resolveOpenAIImagesRequestModel(req *OpenAIImagesRequest) string {
	if req == nil {
		return ""
	}
	if requestModel := strings.TrimSpace(req.RequestModel); requestModel != "" {
		return requestModel
	}
	return strings.TrimSpace(req.Model)
}

func resolveOpenAIImageTaskRequestModel(task *OpenAIImageTask) string {
	if task == nil {
		return ""
	}
	if requestModel := strings.TrimSpace(task.RequestModel); requestModel != "" {
		return requestModel
	}
	return strings.TrimSpace(task.Model)
}

func (task *OpenAIImageTask) ToImagesRequest() *OpenAIImagesRequest {
	if task == nil {
		return nil
	}
	size := task.imageInputSize()
	req := &OpenAIImagesRequest{
		originalSize:                 &size,
		Endpoint:                     strings.TrimSpace(task.Endpoint),
		ContentType:                  strings.TrimSpace(task.ContentType),
		Multipart:                    task.Multipart,
		Model:                        strings.TrimSpace(task.Model),
		RequestModel:                 resolveOpenAIImageTaskRequestModel(task),
		ExplicitModel:                task.ExplicitModel,
		Prompt:                       strings.TrimSpace(task.Prompt),
		decodedPrompt:                task.decodedPrompt,
		hasDecodedPrompt:             task.hasDecodedPrompt,
		promptBeforeClaritySuffix:    task.promptBeforeClaritySuffix,
		hasPromptBeforeClaritySuffix: task.hasPromptBeforeClaritySuffix,
		Stream:                       task.Stream,
		N:                            task.N,
		ExplicitN:                    task.ExplicitN,
		Size:                         strings.TrimSpace(task.Size),
		ExplicitSize:                 task.ExplicitSize,
		SizeTier:                     normalizeOpenAIImageSizeTier(task.imageInputSize()),
		ResponseFormat:               strings.ToLower(strings.TrimSpace(task.ResponseFormat)),
		Quality:                      strings.TrimSpace(task.Quality),
		Complexity:                   strings.TrimSpace(task.Complexity),
		FrameCount:                   cloneOpenAIImageIntPtr(task.FrameCount),
		FrameDurationMS:              cloneOpenAIImageIntPtr(task.FrameDurationMS),
		SVG:                          cloneOpenAIImagesSVGOptions(task.SVG),
		svgPresent:                   task.svgPresent,
		MarkupImageURL:               strings.TrimSpace(task.MarkupImageURL),
		MarkupUpload:                 cloneOpenAIImagesUploadPtr(task.MarkupUpload),
		Background:                   strings.TrimSpace(task.Background),
		OutputFormat:                 strings.TrimSpace(task.OutputFormat),
		Moderation:                   strings.TrimSpace(task.Moderation),
		InputFidelity:                strings.TrimSpace(task.InputFidelity),
		Style:                        strings.TrimSpace(task.Style),
		OutputCompression:            cloneOpenAIImageIntPtr(task.OutputCompression),
		PartialImages:                cloneOpenAIImageIntPtr(task.PartialImages),
		HasMask:                      task.HasMask,
		HasNativeOptions:             task.HasNativeOptions,
		RequiredCapability:           task.ImagesCapability,
		InputImageURLs:               cloneOpenAIImageStringSlice(task.InputImageURLs),
		MaskImageURL:                 strings.TrimSpace(task.MaskImageURL),
		Uploads:                      cloneOpenAIImagesUploadSlice(task.Uploads),
		MaskUpload:                   cloneOpenAIImagesUploadPtr(task.MaskUpload),
		referenceInputs:              cloneOpenAIReferenceInputs(task.referenceInputs),
		Body:                         cloneOpenAIImageBytes(task.Body),
		bodyHash:                     strings.TrimSpace(task.bodyHash),
		preuploadBinding:             cloneOpenAIImagePreuploadBinding(task.preuploadBinding),
		referenceValuesNormalized:    false,
	}
	if err := normalizeOpenAIImagesRequestReferenceValues(req); err != nil {
		req.referenceNormalizationError = err
	}

	if req.N <= 0 {
		req.N = 1
	}
	if req.bodyHash == "" {
		req.bodyHash = hashOpenAIImageBody(req.Body)
	}
	if !req.HasMask && (req.MaskUpload != nil || req.MaskImageURL != "") {
		req.HasMask = true
	}
	if !req.HasNativeOptions && (req.Quality != "" || req.Background != "" || req.OutputFormat != "" || req.Moderation != "" || req.InputFidelity != "" || req.Style != "" || req.OutputCompression != nil || req.PartialImages != nil || req.Complexity != "" || req.FrameCount != nil || req.FrameDurationMS != nil || req.SVG != nil || req.MarkupImageURL != "" || req.MarkupUpload != nil) {
		req.HasNativeOptions = true
	}
	req.RequiredCapability = classifyOpenAIImagesCapability(req)
	return req
}

func cloneOpenAIImageBytes(src []byte) []byte {
	if len(src) == 0 {
		return nil
	}
	dst := make([]byte, len(src))
	copy(dst, src)
	return dst
}

func cloneOpenAIImageStringSlice(src []string) []string {
	if len(src) == 0 {
		return nil
	}
	dst := make([]string, len(src))
	copy(dst, src)
	return dst
}

func cloneOpenAIImageIntPtr(src *int) *int {
	if src == nil {
		return nil
	}
	value := *src
	return &value
}

func cloneOpenAIImageInt64Ptr(src *int64) *int64 {
	if src == nil {
		return nil
	}
	value := *src
	return &value
}

func cloneFireFlyReferenceBlobs(src []FireFlyReferenceBlob) []FireFlyReferenceBlob {
	if len(src) == 0 {
		return nil
	}
	dst := make([]FireFlyReferenceBlob, len(src))
	copy(dst, src)
	return dst
}

func cloneFireFlyReferenceBytesCache(src []fireFlyReferenceBytesCache) []fireFlyReferenceBytesCache {
	if len(src) == 0 {
		return nil
	}
	dst := make([]fireFlyReferenceBytesCache, len(src))
	for i := range src {
		dst[i] = src[i]
		dst[i].Data = cloneOpenAIImageBytes(src[i].Data)
	}
	return dst
}

func copyFireFlyReferenceCaches(dst, src *OpenAIImageTask) {
	if dst == nil || src == nil {
		return
	}
	dst.fireFlyReferenceBlobs = cloneFireFlyReferenceBlobs(src.fireFlyReferenceBlobs)
	dst.fireFlyReferenceBlobsKey = src.fireFlyReferenceBlobsKey
	dst.fireFlyReferenceBytes = cloneFireFlyReferenceBytesCache(src.fireFlyReferenceBytes)
}

func (task *OpenAIImageTask) SetOpenAIImagePreuploadBinding(binding *OpenAIImagePreuploadBinding) {
	if task == nil {
		return
	}
	task.preuploadBinding = cloneOpenAIImagePreuploadBinding(binding)
}

func (task *OpenAIImageTask) OpenAIImagePreuploadBinding() *OpenAIImagePreuploadBinding {
	if task == nil {
		return nil
	}
	return cloneOpenAIImagePreuploadBinding(task.preuploadBinding)
}

func (task *OpenAIImageTask) SetOpenAIImagePreuploadGroupID(groupID *int64) {
	if task == nil {
		return
	}
	task.preuploadBindingGroupID = cloneOpenAIImageInt64Ptr(groupID)
}

func (task *OpenAIImageTask) openAIImagePreuploadGroupID() *int64 {
	if task == nil {
		return nil
	}
	return cloneOpenAIImageInt64Ptr(task.preuploadBindingGroupID)
}

func (r *OpenAIImagesRequest) OpenAIImagePreuploadBinding() *OpenAIImagePreuploadBinding {
	if r == nil {
		return nil
	}
	return cloneOpenAIImagePreuploadBinding(r.preuploadBinding)
}

func cloneOpenAIImagesSVGOptions(src *OpenAIImagesSVGOptions) *OpenAIImagesSVGOptions {
	if src == nil {
		return nil
	}
	options := *src
	if src.Reasoning != nil {
		reasoning := *src.Reasoning
		options.Reasoning = &reasoning
	}
	return &options
}

func cloneOpenAIImagesUploadPtr(src *OpenAIImagesUpload) *OpenAIImagesUpload {
	if src == nil {
		return nil
	}
	upload := *src
	upload.Data = cloneOpenAIImageBytes(src.Data)
	return &upload
}

func cloneOpenAIImagesUploadSlice(src []OpenAIImagesUpload) []OpenAIImagesUpload {
	if len(src) == 0 {
		return nil
	}
	dst := make([]OpenAIImagesUpload, len(src))
	for i := range src {
		dst[i] = src[i]
		dst[i].Data = cloneOpenAIImageBytes(src[i].Data)
	}
	return dst
}

func hashOpenAIImageBody(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:8])
}
