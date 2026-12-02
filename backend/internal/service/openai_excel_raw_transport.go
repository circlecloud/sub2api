package service

import "encoding/json"

type excelTransportMode string

const (
	excelTransportJSONEnvelope excelTransportMode = "JSON_ENVELOPE"
	excelTransportCustom       excelTransportMode = "CUSTOM"
)

// RAW provenance stays in Go values, separate from the client envelope's JSON.
type excelRawToolEnvelope struct {
	mode             excelTransportMode
	name             string
	envelope         map[string]any
	fields           []string
	metadataFallback bool
	incomplete       bool
}

func excelRawNameValid(name string) bool {
	// The marker and trusted filter share Python 3.12's Unicode 15.0 identifier
	// grammar. Validation preserves the original wire spelling and never trims it.
	return openAIExcelToolFilterIdentifier(name)
}

func excelRawFunctionFragment(text string) string {
	encoded, _ := json.Marshal(text)
	return string(encoded[1 : len(encoded)-1])
}
