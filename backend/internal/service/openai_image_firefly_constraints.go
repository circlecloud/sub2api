package service

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	fireFlyRouteTextFilesMaxBytes = 30 * 1024
	fireFlyPromptMaxCharacters    = 32000
)

type FireFlyImageConstraintReason string

const (
	FireFlyImageConstraintReasonTextFilesExceed30KB FireFlyImageConstraintReason = "text_files_exceed_30kb"
	FireFlyImageConstraintReasonNonTextFile         FireFlyImageConstraintReason = "non_text_file"
	FireFlyImageConstraintReasonUnknownFile         FireFlyImageConstraintReason = "unknown_file"
	FireFlyImageConstraintReasonPromptExceeds32000  FireFlyImageConstraintReason = "prompt_exceeds_32000"
)

type FireFlyImageConstraintResult struct {
	Avoid   bool
	Reason  FireFlyImageConstraintReason
	Detail  string
	Message string
}

func (r FireFlyImageConstraintResult) Err() error {
	if !r.Avoid {
		return nil
	}
	if msg := strings.TrimSpace(r.Message); msg != "" {
		return fmt.Errorf("%s", msg)
	}
	return fmt.Errorf("firefly image request is not compatible: %s", r.Reason)
}

func ComputeFireFlyImageConstraintsForTask(task *OpenAIImageTask) FireFlyImageConstraintResult {
	if task == nil {
		return FireFlyImageConstraintResult{}
	}
	return ComputeFireFlyImageConstraintsForRequest(task.ToImagesRequest())
}

func ComputeFireFlyImageConstraintsForRequest(parsed *OpenAIImagesRequest) FireFlyImageConstraintResult {
	if parsed == nil {
		return FireFlyImageConstraintResult{}
	}
	if result := fireFlyTextFileEligibilityConstraint(parsed); result.Avoid {
		return result
	}
	return fireFlyPromptLengthConstraint(parsed)
}

func fireFlyTextFileEligibilityConstraint(parsed *OpenAIImagesRequest) FireFlyImageConstraintResult {
	if parsed == nil {
		return FireFlyImageConstraintResult{}
	}
	totalBytes := 0
	inputs, err := collectOpenAIReferenceInputs(parsed)
	if err != nil {
		return FireFlyImageConstraintResult{Avoid: true, Reason: FireFlyImageConstraintReasonUnknownFile}
	}
	for _, ref := range inputs {
		if classifyOpenAIImagesMultipartReferenceField(ref.FieldName) != "file" {
			continue
		}
		file, known := fireFlyKnownReferenceFile(ref)
		if !known {
			return FireFlyImageConstraintResult{
				Avoid:   true,
				Reason:  FireFlyImageConstraintReasonUnknownFile,
				Detail:  "file reference size or content type is unknown before routing",
				Message: "FireFly image upstream supports only inline or uploaded text file references under 30KB for this route; use Web Backend or Responses instead.",
			}
		}
		if !fireFlyKnownReferenceFileIsSupportedText(file, ref.FileName) {
			return FireFlyImageConstraintResult{
				Avoid:   true,
				Reason:  FireFlyImageConstraintReasonNonTextFile,
				Detail:  fmt.Sprintf("file reference %q is not text", coalesceOpenAIFileName(file.FileName, ref.FileName)),
				Message: "FireFly image upstream supports only text file references for this route; use Web Backend or Responses instead.",
			}
		}
		totalBytes += len(file.Data)
		if totalBytes >= fireFlyRouteTextFilesMaxBytes {
			return FireFlyImageConstraintResult{
				Avoid:   true,
				Reason:  FireFlyImageConstraintReasonTextFilesExceed30KB,
				Detail:  fmt.Sprintf("text file references total %d bytes, limit is less than %d bytes", totalBytes, fireFlyRouteTextFilesMaxBytes),
				Message: "FireFly image upstream supports only text file references with total size under 30KB for this route; use Web Backend or Responses instead.",
			}
		}
	}
	return FireFlyImageConstraintResult{}
}

type fireFlyKnownReferenceFileInfo struct {
	Data        []byte
	ContentType string
	FileName    string
}

func fireFlyKnownReferenceFile(ref openAIReferenceInput) (fireFlyKnownReferenceFileInfo, bool) {
	if ref.Upload != nil {
		return fireFlyKnownReferenceFileInfo{Data: ref.Upload.Data, ContentType: ref.Upload.ContentType, FileName: coalesceOpenAIFileName(ref.Upload.FileName, ref.FileName)}, true
	}
	value := strings.TrimSpace(ref.Value)
	if value == "" || !isOpenAIReferenceDataURL(value) {
		return fireFlyKnownReferenceFileInfo{}, false
	}
	data, contentType, err := decodeOpenAIReferenceInputDataURL(value, false)
	if err != nil {
		return fireFlyKnownReferenceFileInfo{}, false
	}
	return fireFlyKnownReferenceFileInfo{Data: data, ContentType: contentType, FileName: ref.FileName}, true
}

func fireFlyKnownReferenceFileIsSupportedText(file fireFlyKnownReferenceFileInfo, fallbackFileName string) bool {
	fileName := coalesceOpenAIFileName(file.FileName, fallbackFileName)
	return validateFireFlyTextFileData(file.Data, file.ContentType, fileName) == nil
}

func fireFlyPromptLengthConstraint(parsed *OpenAIImagesRequest) FireFlyImageConstraintResult {
	if parsed == nil {
		return FireFlyImageConstraintResult{}
	}
	textFiles := knownFireFlyTextFileReferences(parsed)
	prompt := parsed.Prompt
	if len(textFiles) > 0 {
		prompt = buildImagePromptWithTextFiles(prompt, textFiles)
	}
	return validateFireFlyPromptCharacterLimit(prompt)
}

func knownFireFlyTextFileReferences(parsed *OpenAIImagesRequest) []fireFlyTextFileReference {
	if parsed == nil {
		return nil
	}
	inputs := collectFireFlyTextFileReferenceInputs(parsed)
	if len(inputs) == 0 {
		return nil
	}
	files := make([]fireFlyTextFileReference, 0, len(inputs))
	for index, input := range inputs {
		file, ok := knownFireFlyTextFileReference(input, index+1)
		if !ok || strings.TrimSpace(file.Content) == "" {
			continue
		}
		files = append(files, file)
	}
	return files
}

func knownFireFlyTextFileReference(ref fireFlyNativeReferenceInput, index int) (fireFlyTextFileReference, bool) {
	if ref.Upload != nil {
		return fireFlyTextFileReference{
			FileName: fireFlyTextFileName(ref.Upload.FileName, ref.Upload.ContentType, index),
			Content:  string(ref.Upload.Data),
		}, true
	}
	rawURL := strings.TrimSpace(ref.URL)
	if rawURL == "" || !isOpenAIReferenceDataURL(rawURL) {
		return fireFlyTextFileReference{}, false
	}
	data, contentType, err := decodeOpenAIReferenceInputDataURL(rawURL, false)
	if err != nil {
		return fireFlyTextFileReference{}, false
	}
	return fireFlyTextFileReference{
		FileName: fireFlyTextFileName(ref.FileName, contentType, index),
		Content:  string(data),
	}, true
}

func validateFireFlyPromptCharacterLimit(prompt string) FireFlyImageConstraintResult {
	characters := utf8.RuneCountInString(strings.TrimSpace(prompt))
	if characters <= fireFlyPromptMaxCharacters {
		return FireFlyImageConstraintResult{}
	}
	return FireFlyImageConstraintResult{
		Avoid:   true,
		Reason:  FireFlyImageConstraintReasonPromptExceeds32000,
		Detail:  fmt.Sprintf("firefly prompt is %d characters, limit is %d characters", characters, fireFlyPromptMaxCharacters),
		Message: fmt.Sprintf("FireFly image prompt exceeds %d characters after attaching text files; use Web Backend or Responses instead.", fireFlyPromptMaxCharacters),
	}
}
