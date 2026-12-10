package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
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

// validateStructuredResponse checks an upstream reply against the requested
// JSON schema. It returns nil for replies it must not or cannot judge: a tool
// call is not the final answer, and a schema outside the supported subset
// must never cost a repair inference and a 422 for a correct answer. The same
// holds for a schema whose validation does not fit the step budget.
func validateStructuredResponse(raw []byte, schema map[string]any) error {
	return validateStructuredResponseContext(context.Background(), raw, schema)
}

// validateStructuredResponseContext is validateStructuredResponse for a
// request: the run also ends, without a verdict, when ctx is cancelled.
func validateStructuredResponseContext(ctx context.Context, raw []byte, schema map[string]any) error {
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return fmt.Errorf("invalid response JSON: %w", err)
	}
	return validateStructuredPayload(ctx, payload, schema)
}

// validateStructuredPayload is validateStructuredResponseContext on a decoded
// reply. It does not change payload.
func validateStructuredPayload(ctx context.Context, payload map[string]any, schema map[string]any) error {
	if replyCarriesToolCalls(payload) {
		return nil
	}
	value, err := extractStructuredValue(payload)
	if err != nil {
		return err
	}
	validator := &schemaValidator{root: schema, ctx: ctx}
	if !validator.supports(schema, 0) {
		return nil
	}
	if err := validator.validate(schema, value, "$", 0); !errors.Is(err, errSchemaNotValidatable) {
		return err
	}
	if validator.steps > maxSchemaValidationSteps {
		log.Printf("[structured] schema needs more than %d validation steps; reply accepted unvalidated", maxSchemaValidationSteps)
	}
	return nil
}

func firstChoiceMessage(payload map[string]any) (map[string]any, bool) {
	choices, ok := payload["choices"].([]any)
	if !ok || len(choices) == 0 {
		return nil, false
	}
	choice, _ := choices[0].(map[string]any)
	message, _ := choice["message"].(map[string]any)
	return message, true
}

// replyCarriesToolCalls recognises a tool call in the OpenAI shape
// (message.tool_calls) and in the Anthropic shape (a tool_use block).
func replyCarriesToolCalls(payload map[string]any) bool {
	if message, ok := firstChoiceMessage(payload); ok {
		calls, _ := message["tool_calls"].([]any)
		return len(calls) > 0
	}
	blocks, _ := payload["content"].([]any)
	for _, blockValue := range blocks {
		if block, _ := blockValue.(map[string]any); block["type"] == "tool_use" {
			return true
		}
	}
	return false
}

func extractStructuredValue(payload map[string]any) (any, error) {
	if message, ok := firstChoiceMessage(payload); ok {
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

// maxSchemaDepth bounds both the schema walk and the validation recursion
// ($ref hops and value nesting alike), so a reference cycle cannot spin.
const maxSchemaDepth = 64

// errSchemaNotValidatable marks a schema (or a value nested too deeply, or a
// run that used up its step budget) that the validator cannot judge. It is
// never reported to a client.
var errSchemaNotValidatable = errors.New("schema is outside the supported subset")

// schemaAnnotationKeywords describe a schema without constraining the value.
var schemaAnnotationKeywords = map[string]bool{
	"$schema": true, "$id": true, "$comment": true, "title": true, "description": true,
	"default": true, "examples": true, "deprecated": true, "readOnly": true,
	"writeOnly": true, "format": true,
}

var schemaPointerUnescaper = strings.NewReplacer("~1", "/", "~0", "~")

// maxSchemaValidationSteps bounds the work of one validation run, counted in
// schema-node visits. The depth limit alone does not: nested $ref with anyOf
// or oneOf re-validates the same target once per candidate, which doubles
// the work at every level, and the request holds the inference slot meanwhile.
// An ordinary reply needs about one visit per JSON value, far below this.
const maxSchemaValidationSteps = 50_000

// schemaContextCheckEvery is how many visits pass between two looks at the
// request context.
const schemaContextCheckEvery = 256

// compileSchemaPattern compiles a schema "pattern"; tests replace it to count
// compilations.
var compileSchemaPattern = regexp.Compile

// maxCachedSchemaPatterns bounds how many compiled patterns one validation run
// keeps: only the most recent one. A compiled pattern can be hundreds of KiB
// for a short source (repeats expand) and the schema comes from the client, so
// the cache must not hold more than the code without it did. One slot still
// covers the common case, many array items checked against the same pattern.
const maxCachedSchemaPatterns = 1

type schemaValidator struct {
	root  map[string]any
	ctx   context.Context // optional; a cancelled request ends the run
	steps int             // schema-node visits so far in this run
	// patterns holds the most recently compiled "pattern" keyword of this run
	// (at most maxCachedSchemaPatterns), so consecutive values that share a
	// pattern (array items) compile it once, not per value.
	patterns map[string]*regexp.Regexp
}

// pattern returns the compiled form of a schema pattern. The most recent one is
// reused; on a miss the cache is emptied before compiling, so the old program
// can be collected and no more than one compiled pattern is live at a time.
// An invalid pattern returns the compile error every time, as before.
func (v *schemaValidator) pattern(pattern string) (*regexp.Regexp, error) {
	if compiled, ok := v.patterns[pattern]; ok {
		return compiled, nil
	}
	clear(v.patterns)
	compiled, err := compileSchemaPattern(pattern)
	if err != nil {
		return nil, err
	}
	if v.patterns == nil {
		v.patterns = make(map[string]*regexp.Regexp, maxCachedSchemaPatterns)
	}
	v.patterns[pattern] = compiled
	return compiled, nil
}

// spend counts one schema-node visit. It returns false when the run has to
// stop without a verdict: the budget is used up or the request is cancelled.
func (v *schemaValidator) spend() bool {
	v.steps++
	if v.steps > maxSchemaValidationSteps {
		return false
	}
	if v.ctx == nil || v.steps%schemaContextCheckEvery != 1 {
		return true
	}
	return v.ctx.Err() == nil
}

// resolveRef follows a reference into the root schema's own definitions.
// Anything else (remote documents, anchors, deeper pointers) is unsupported.
func (v *schemaValidator) resolveRef(ref string) (map[string]any, bool) {
	if ref == "#" {
		return v.root, true
	}
	for _, container := range []string{"$defs", "definitions"} {
		name, isLocal := strings.CutPrefix(ref, "#/"+container+"/")
		if !isLocal {
			continue
		}
		definitions, _ := v.root[container].(map[string]any)
		target, ok := definitions[schemaPointerUnescaper.Replace(name)].(map[string]any)
		return target, ok
	}
	return nil, false
}

// supports reports whether every keyword in the schema tree is one the
// validator implements (or an annotation it may ignore).
func (v *schemaValidator) supports(node any, depth int) bool {
	schema, ok := node.(map[string]any)
	if !ok || depth > maxSchemaDepth {
		return false
	}
	for key, raw := range schema {
		if schemaAnnotationKeywords[key] || strings.HasPrefix(key, "x-") {
			continue
		}
		if !v.supportsKeyword(key, raw, depth+1) {
			return false
		}
	}
	return true
}

func (v *schemaValidator) supportsKeyword(key string, raw any, depth int) bool {
	switch key {
	case "const":
		return true
	case "type":
		return schemaTypeNames(raw) != nil
	case "enum", "required":
		_, ok := raw.([]any)
		return ok
	case "minItems", "maxItems", "minLength", "maxLength", "minimum", "maximum":
		_, ok := schemaNumber(map[string]any{key: raw}, key)
		return ok
	case "pattern":
		pattern, ok := raw.(string)
		_, err := v.pattern(pattern)
		return ok && err == nil
	case "$ref":
		ref, _ := raw.(string)
		_, ok := v.resolveRef(ref)
		return ok
	case "additionalProperties":
		_, isBool := raw.(bool)
		return isBool || v.supports(raw, depth)
	case "items":
		return v.supports(raw, depth)
	case "properties", "$defs", "definitions":
		children, ok := raw.(map[string]any)
		return ok && v.supportsEach(mapValues(children), depth)
	case "anyOf", "oneOf", "allOf":
		children, ok := raw.([]any)
		return ok && v.supportsEach(children, depth)
	}
	return false
}

func (v *schemaValidator) supportsEach(children []any, depth int) bool {
	for _, child := range children {
		if !v.supports(child, depth) {
			return false
		}
	}
	return true
}

func mapValues(source map[string]any) []any {
	values := make([]any, 0, len(source))
	for _, value := range source {
		values = append(values, value)
	}
	return values
}

func (v *schemaValidator) validate(schema map[string]any, value any, path string, depth int) error {
	if depth > maxSchemaDepth || !v.spend() {
		return errSchemaNotValidatable
	}
	if err := v.validateComposition(schema, value, path, depth+1); err != nil {
		return err
	}
	if enum, ok := schema["enum"].([]any); ok && !containsJSONValue(enum, value) {
		return fmt.Errorf("%s is not in enum", path)
	}
	if constant, ok := schema["const"]; ok && !containsJSONValue([]any{constant}, value) {
		return fmt.Errorf("%s does not equal the required constant", path)
	}
	if kinds := schemaTypeNames(schema["type"]); len(kinds) > 0 && !jsonTypeMatchesAny(kinds, value) {
		return fmt.Errorf("%s must be %s", path, strings.Join(kinds, " or "))
	}
	switch typed := value.(type) {
	case map[string]any:
		return v.validateObject(schema, typed, path, depth+1)
	case []any:
		return v.validateArray(schema, typed, path, depth+1)
	case string:
		return v.validateJSONString(schema, typed, path)
	case json.Number:
		return validateJSONNumber(schema, typed, path)
	}
	return nil
}

// validateComposition applies $ref, allOf, anyOf and oneOf. A candidate that
// cannot be judged makes the whole result unjudgeable rather than a mismatch.
func (v *schemaValidator) validateComposition(schema map[string]any, value any, path string, depth int) error {
	if ref, ok := schema["$ref"].(string); ok {
		target, found := v.resolveRef(ref)
		if !found {
			return errSchemaNotValidatable
		}
		if err := v.validate(target, value, path, depth); err != nil {
			return err
		}
	}
	all, _ := schema["allOf"].([]any)
	for _, candidate := range all {
		subSchema, _ := candidate.(map[string]any)
		if err := v.validate(subSchema, value, path, depth); err != nil {
			return err
		}
	}
	for _, key := range []string{"anyOf", "oneOf"} {
		candidates, ok := schema[key].([]any)
		if !ok {
			continue
		}
		matches, err := v.countMatches(candidates, value, path, depth)
		if err != nil {
			return err
		}
		if matches == 0 || (key == "oneOf" && matches != 1) {
			return fmt.Errorf("%s does not satisfy %s", path, key)
		}
	}
	return nil
}

func (v *schemaValidator) countMatches(candidates []any, value any, path string, depth int) (int, error) {
	matches := 0
	for _, candidate := range candidates {
		subSchema, _ := candidate.(map[string]any)
		err := v.validate(subSchema, value, path, depth)
		if errors.Is(err, errSchemaNotValidatable) {
			return 0, err
		}
		if err == nil {
			matches++
		}
	}
	return matches, nil
}

func (v *schemaValidator) validateObject(schema, object map[string]any, path string, depth int) error {
	required, _ := schema["required"].([]any)
	for _, raw := range required {
		name, _ := raw.(string)
		if _, ok := object[name]; !ok {
			return fmt.Errorf("%s is missing required property %q", path, name)
		}
	}
	properties, _ := schema["properties"].(map[string]any)
	extraSchema, _ := schema["additionalProperties"].(map[string]any)
	for name, value := range object {
		subSchema, known := properties[name].(map[string]any)
		if !known {
			subSchema = extraSchema
		}
		if _, declared := properties[name]; !declared && schema["additionalProperties"] == false {
			return fmt.Errorf("%s has unexpected property %q", path, name)
		}
		if subSchema == nil {
			continue
		}
		if err := v.validate(subSchema, value, path+"."+name, depth); err != nil {
			return err
		}
	}
	return nil
}

func (v *schemaValidator) validateArray(schema map[string]any, values []any, path string, depth int) error {
	if min, ok := schemaNumber(schema, "minItems"); ok && float64(len(values)) < min {
		return fmt.Errorf("%s has too few items", path)
	}
	if max, ok := schemaNumber(schema, "maxItems"); ok && float64(len(values)) > max {
		return fmt.Errorf("%s has too many items", path)
	}
	itemSchema, _ := schema["items"].(map[string]any)
	if itemSchema == nil {
		return nil
	}
	for index, value := range values {
		if err := v.validate(itemSchema, value, fmt.Sprintf("%s[%d]", path, index), depth); err != nil {
			return err
		}
	}
	return nil
}

func (v *schemaValidator) validateJSONString(schema map[string]any, value, path string) error {
	if min, ok := schemaNumber(schema, "minLength"); ok && float64(len([]rune(value))) < min {
		return fmt.Errorf("%s is too short", path)
	}
	if max, ok := schemaNumber(schema, "maxLength"); ok && float64(len([]rune(value))) > max {
		return fmt.Errorf("%s is too long", path)
	}
	if pattern, ok := schema["pattern"].(string); ok {
		compiled, err := v.pattern(pattern)
		if err != nil {
			return errSchemaNotValidatable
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

// schemaTypeNames returns the declared type names: "type" may be one name or
// a list of names. It returns nil for any other form.
func schemaTypeNames(declared any) []string {
	switch typed := declared.(type) {
	case string:
		return []string{typed}
	case []any:
		names := make([]string, 0, len(typed))
		for _, raw := range typed {
			name, ok := raw.(string)
			if !ok {
				return nil
			}
			names = append(names, name)
		}
		return names
	}
	return nil
}

func jsonTypeMatchesAny(kinds []string, value any) bool {
	for _, kind := range kinds {
		if jsonTypeMatches(kind, value) {
			return true
		}
	}
	return false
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
	return b.upstreamClient(authKind).Do(request)
}
