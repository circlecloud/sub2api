package service

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/imroc/req/v3"
)

func (s *OpenAIGatewayService) materializeOpenAIBackendReferenceInputs(
	ctx context.Context,
	client *req.Client,
	headers http.Header,
	inputs []openAIReferenceInput,
	binding *OpenAIImagePreuploadBinding,
) ([]openAIUploadedImage, error) {
	return s.materializeOpenAIBackendReferenceInputsForRequest(ctx, client, headers, nil, inputs, binding)
}

func (s *OpenAIGatewayService) materializeOpenAIBackendReferenceInputsForRequest(
	ctx context.Context,
	client *req.Client,
	headers http.Header,
	req *OpenAIImagesRequest,
	inputs []openAIReferenceInput,
	binding *OpenAIImagePreuploadBinding,
) ([]openAIUploadedImage, error) {
	if len(inputs) == 0 {
		return nil, nil
	}
	if binding == nil {
		decodedUploads, err := s.decodeOpenAIReferenceInputsForRequest(ctx, req, inputs)
		if err != nil {
			return nil, err
		}
		return uploadOpenAIImageFiles(ctx, client, headers, decodedUploads)
	}

	uploadedImages := make([]openAIUploadedImage, len(inputs))
	rawUploads := make([]OpenAIImagesUpload, 0)
	rawPositions := make([]int, 0)
	for i, input := range inputs {
		if refID := openAIBackendReferenceInputPreuploadRefID(input); refID != "" {
			uploaded, ok := binding.FilesByRefID[refID]
			if !ok {
				return nil, NewOpenAIImagePreuploadMissingError(refID, nil)
			}
			uploadedImages[i] = uploaded
			continue
		}

		decoded, err := s.decodeOpenAIReferenceInputsForRequest(ctx, req, []openAIReferenceInput{input})
		if err != nil {
			return nil, err
		}
		if len(decoded) != 1 {
			return nil, fmt.Errorf("decode reference input %d returned %d uploads", i+1, len(decoded))
		}
		rawUploads = append(rawUploads, decoded[0])
		rawPositions = append(rawPositions, i)
	}
	if len(rawUploads) == 0 {
		return uploadedImages, nil
	}

	rawUploaded, err := uploadOpenAIImageFiles(ctx, client, headers, rawUploads)
	if err != nil {
		return nil, err
	}
	if len(rawUploaded) != len(rawPositions) {
		return nil, fmt.Errorf("upstream returned %d uploaded images for %d inputs", len(rawUploaded), len(rawPositions))
	}
	for i, uploaded := range rawUploaded {
		uploadedImages[rawPositions[i]] = uploaded
	}
	return uploadedImages, nil
}

func openAIBackendReferenceInputPreuploadRefID(input openAIReferenceInput) string {
	if refID := strings.TrimSpace(input.RefID); refID != "" {
		return refID
	}
	if refID, ok := parseOpenAIImagePreuploadRefFromString(input.Value); ok {
		return refID
	}
	return ""
}
