package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strings"
)

func structuredResponseSchema(reqMap map[string]any) (map[string]any, bool) {
	format, ok := reqMap["response_format"].(map[string]any)
	if !ok || format["type"] != "json_schema" {
		return nil, false
	}
	spec, ok := format["json_schema"].(map[string]any)
	if !ok {
		return nil, false
	}
	schema, ok := spec["schema"].(map[string]any)
	return schema, ok
}

func prepareStructuredOutput(reqMap map[string]any, requestPath string) bool {
	schema, ok := structuredResponseSchema(reqMap)
	if !ok {
		return false
	}
	encoded, err := json.Marshal(schema)
	if err != nil || len(encoded) == 0 {
		return false
	}
	if len(encoded) > 16*1024 {
		encoded = encoded[:16*1024]
	}
	instruction := "Return exactly one JSON value matching this JSON schema, with no Markdown: " + string(encoded)
	if system, ok := reqMap["system"].(string); ok {
		reqMap["system"] = instruction + "\n\n" + system
	} else {
		messages, _ := reqMap["messages"].([]any)
		reqMap["messages"] = append([]any{map[string]any{"role": "system", "content": instruction}}, messages...)
	}
	if strings.Contains(requestPath, "/ollama/") || strings.Contains(requestPath, "/api/chat") {
		reqMap["format"] = schema
	}
	return true
}

func validateStructuredResponse(raw []byte, schema map[string]any) error {
	value, err := extractStructuredValue(raw)
	if err != nil {
		return err
	}
	return validateJSONSchema(schema, value, "$")
}

func extractStructuredValue(raw []byte) (any, error) {
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("invalid response JSON: %w", err)
	}
	if choices, ok := payload["choices"].([]any); ok && len(choices) > 0 {
		choice, _ := choices[0].(map[string]any)
		message, _ := choice["message"].(map[string]any)
		return decodeStructuredContent(message["content"])
	}
	if content, ok := payload["content"].([]any); ok {
		for _, blockValue := range content {
			block, _ := blockValue.(map[string]any)
			if block["type"] == "text" {
				return decodeStructuredContent(block["text"])
			}
		}
	}
	return nil, fmt.Errorf("response does not contain structured content")
}

func decodeStructuredContent(content any) (any, error) {
	text, ok := content.(string)
	if !ok {
		return nil, fmt.Errorf("structured content is not text")
	}
	var value any
	decoder := json.NewDecoder(strings.NewReader(strings.TrimSpace(text)))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return nil, fmt.Errorf("invalid JSON content: %w", err)
	}
	return value, nil
}

func validateJSONSchema(schema map[string]any, value any, path string) error {
	if ref, ok := schema["$ref"].(string); ok && ref != "" {
		return fmt.Errorf("%s uses unsupported schema $ref %q", path, ref)
	}
	if all, ok := schema["allOf"].([]any); ok {
		for _, candidate := range all {
			subSchema, ok := candidate.(map[string]any)
			if !ok {
				return fmt.Errorf("%s has invalid allOf schema", path)
			}
			if err := validateJSONSchema(subSchema, value, path); err != nil {
				return err
			}
		}
	}
	if err := validateSchemaAlternatives(schema, value, path); err != nil {
		return err
	}
	if enum, ok := schema["enum"].([]any); ok && !containsJSONValue(enum, value) {
		return fmt.Errorf("%s is not in enum", path)
	}
	if kind, ok := schema["type"].(string); ok && !jsonTypeMatches(kind, value) {
		return fmt.Errorf("%s must be %s", path, kind)
	}
	switch typed := value.(type) {
	case map[string]any:
		return validateJSONObject(schema, typed, path)
	case []any:
		return validateJSONArray(schema, typed, path)
	case string:
		return validateJSONString(schema, typed, path)
	case json.Number:
		return validateJSONNumber(schema, typed, path)
	}
	return nil
}

func validateSchemaAlternatives(schema map[string]any, value any, path string) error {
	for _, key := range []string{"anyOf", "oneOf"} {
		raw, ok := schema[key].([]any)
		if !ok {
			continue
		}
		matches := 0
		for _, candidate := range raw {
			subSchema, ok := candidate.(map[string]any)
			if ok && validateJSONSchema(subSchema, value, path) == nil {
				matches++
			}
		}
		if matches == 0 || (key == "oneOf" && matches != 1) {
			return fmt.Errorf("%s does not satisfy %s", path, key)
		}
	}
	return nil
}

func validateJSONObject(schema, object map[string]any, path string) error {
	required, _ := schema["required"].([]any)
	for _, raw := range required {
		name, _ := raw.(string)
		if _, ok := object[name]; !ok {
			return fmt.Errorf("%s is missing required property %q", path, name)
		}
	}
	properties, _ := schema["properties"].(map[string]any)
	additionalAllowed := schema["additionalProperties"] != false
	for name, value := range object {
		rawSchema, known := properties[name]
		if !known {
			if !additionalAllowed {
				return fmt.Errorf("%s has unexpected property %q", path, name)
			}
			continue
		}
		subSchema, ok := rawSchema.(map[string]any)
		if ok {
			if err := validateJSONSchema(subSchema, value, path+"."+name); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateJSONArray(schema map[string]any, values []any, path string) error {
	if min, ok := schemaNumber(schema, "minItems"); ok && float64(len(values)) < min {
		return fmt.Errorf("%s has too few items", path)
	}
	if max, ok := schemaNumber(schema, "maxItems"); ok && float64(len(values)) > max {
		return fmt.Errorf("%s has too many items", path)
	}
	itemSchema, _ := schema["items"].(map[string]any)
	for index, value := range values {
		if itemSchema != nil {
			if err := validateJSONSchema(itemSchema, value, fmt.Sprintf("%s[%d]", path, index)); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateJSONString(schema map[string]any, value, path string) error {
	if min, ok := schemaNumber(schema, "minLength"); ok && float64(len([]rune(value))) < min {
		return fmt.Errorf("%s is too short", path)
	}
	if max, ok := schemaNumber(schema, "maxLength"); ok && float64(len([]rune(value))) > max {
		return fmt.Errorf("%s is too long", path)
	}
	if pattern, ok := schema["pattern"].(string); ok {
		compiled, err := regexp.Compile(pattern)
		if err != nil {
			return fmt.Errorf("%s has invalid schema pattern", path)
		}
		if !compiled.MatchString(value) {
			return fmt.Errorf("%s does not match pattern", path)
		}
	}
	return nil
}

func validateJSONNumber(schema map[string]any, value json.Number, path string) error {
	number, err := value.Float64()
	if err != nil {
		return fmt.Errorf("%s is not a number", path)
	}
	if min, ok := schemaNumber(schema, "minimum"); ok && number < min {
		return fmt.Errorf("%s is below minimum", path)
	}
	if max, ok := schemaNumber(schema, "maximum"); ok && number > max {
		return fmt.Errorf("%s is above maximum", path)
	}
	return nil
}

func schemaNumber(schema map[string]any, key string) (float64, bool) {
	switch value := schema[key].(type) {
	case float64:
		return value, true
	case json.Number:
		number, err := value.Float64()
		return number, err == nil
	default:
		return 0, false
	}
}

func jsonTypeMatches(kind string, value any) bool {
	switch kind {
	case "object":
		_, ok := value.(map[string]any)
		return ok
	case "array":
		_, ok := value.([]any)
		return ok
	case "string":
		_, ok := value.(string)
		return ok
	case "number":
		_, ok := value.(json.Number)
		return ok
	case "integer":
		number, ok := value.(json.Number)
		parsed, err := number.Float64()
		return ok && err == nil && math.Trunc(parsed) == parsed
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "null":
		return value == nil
	default:
		return false
	}
}

func containsJSONValue(values []any, target any) bool {
	for _, value := range values {
		left, leftErr := json.Marshal(value)
		right, rightErr := json.Marshal(target)
		if leftErr == nil && rightErr == nil && string(left) == string(right) {
			return true
		}
	}
	return false
}

func addStructuredRepairHint(reqMap map[string]any, validationErr error) {
	messages, _ := reqMap["messages"].([]any)
	reqMap["messages"] = append(messages, map[string]any{
		"role":    "user",
		"content": fmt.Sprintf("The prior response did not match the requested JSON schema: %s. Retry once with valid JSON only.", validationErr),
	})
}

func (b *Bridge) retryStructuredResponse(src *http.Request, reqMap map[string]any, validationErr error, targetURL, hostHeader, authKind string) (*http.Response, error) {
	addStructuredRepairHint(reqMap, validationErr)
	raw, err := json.Marshal(reqMap)
	if err != nil {
		return nil, fmt.Errorf("encode structured repair request: %w", err)
	}
	request, err := b.newProxyAttemptRequest(src, targetURL, hostHeader, authKind, raw)
	if err != nil {
		return nil, err
	}
	return b.httpClient.Do(request)
}
