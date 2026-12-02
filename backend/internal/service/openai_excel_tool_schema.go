package service

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

const excelToolSchemaURL = "https://excel.invalid/client-tool.json"

type excelCompiledToolSchemas map[string]*jsonschema.Schema

type excelLocalSchemaLoader struct{}

func (excelLocalSchemaLoader) Load(string) (any, error) {
	return nil, fmt.Errorf("external tool schema resources are not supported")
}

// Each schema gets its own resource namespace. External references never cause IO.
func compileExcelToolSchemas(tools []any, observations ...excelDashboardEvidence) (excelCompiledToolSchemas, error) {
	compiled := excelCompiledToolSchemas{}
	for _, value := range tools {
		tool, _ := value.(map[string]any)
		if tool["type"] != "function" || tool["parameters"] == nil {
			continue
		}
		name, _ := tool["name"].(string)
		var evidence excelDashboardEvidence
		if len(observations) > 0 {
			evidence = observations[0].withCall(name, nil, tool["parameters"])
		}
		parameters, ok := tool["parameters"].(map[string]any)
		if !ok || parameters == nil {
			evidence.issue("schema_declaration", "/parameters", tool, "object", tool["parameters"], 0, fmt.Errorf("tool parameters must be a JSON object"))
			return nil, excelToolError("schema_invalid")
		}
		raw, err := json.Marshal(parameters)
		if err != nil {
			evidence.report("schema_encode", "/parameters", parameters, err)
			return nil, excelToolError("schema_invalid")
		}
		if len(raw) > 1<<20 {
			evidence.issue("schema_size", "/parameters", parameters, 1<<20, len(raw), 0, fmt.Errorf("tool schema exceeds the byte limit"))
			return nil, excelToolError("schema_invalid")
		}
		if err := validateExcelToolNumberBudget(parameters); err != nil {
			evidence.report("schema_number_budget", "/parameters", parameters, err)
			return nil, excelToolError("schema_invalid")
		}
		compiler := jsonschema.NewCompiler()
		compiler.DefaultDraft(jsonschema.Draft2020)
		compiler.UseLoader(excelLocalSchemaLoader{})
		if err := compiler.AddResource(excelToolSchemaURL, parameters); err != nil {
			evidence.schemaFailure("schema_add_resource", parameters, err)
			return nil, excelToolError("schema_invalid")
		}
		schema, err := compiler.Compile(excelToolSchemaURL)
		if err != nil {
			evidence.schemaFailure("schema_compile", parameters, err)
			return nil, excelToolError("schema_invalid")
		}
		compiled[name] = schema
	}
	return compiled, nil
}

// Bound big.Rat expansion before the compiler or validator sees exact numbers.
func validateExcelToolNumberBudget(value any) error {
	budget := 65536
	var visit func(any, int) error
	visit = func(value any, depth int) error {
		if depth > 128 {
			return fmt.Errorf("tool schema or arguments exceed the nesting limit")
		}
		switch v := value.(type) {
		case json.Number:
			raw := v.String()
			if len(raw) > 4096 {
				return fmt.Errorf("tool number exceeds the precision limit")
			}
			digits := len(raw)
			if at := strings.IndexAny(raw, "eE"); at >= 0 {
				exponent, err := strconv.Atoi(raw[at+1:])
				if err != nil || exponent > 4096 || exponent < -4096 {
					return fmt.Errorf("tool number exceeds the exponent limit")
				}
				if exponent < 0 {
					exponent = -exponent
				}
				digits += exponent
			}
			budget -= digits
			if budget < 0 {
				return fmt.Errorf("tool numbers exceed the validation budget")
			}
		case map[string]any:
			for _, child := range v {
				if err := visit(child, depth+1); err != nil {
					return err
				}
			}
		case []any:
			for _, child := range v {
				if err := visit(child, depth+1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return visit(value, 0)
}

func validateExcelToolArguments(name string, arguments any, compiled excelCompiledToolSchemas, observations ...excelDashboardEvidence) error {
	var evidence excelDashboardEvidence
	if len(observations) > 0 {
		evidence = observations[0]
	}
	if err := validateExcelToolNumberBudget(arguments); err != nil {
		evidence.report("arguments_number_budget", "", arguments, err)
		return excelToolError("schema_mismatch")
	}
	if schema := compiled[name]; schema != nil {
		if err := schema.Validate(arguments); err != nil {
			evidence.schemaFailure("schema_validate", arguments, err)
			return excelToolError("schema_mismatch")
		}
	}
	return nil
}
