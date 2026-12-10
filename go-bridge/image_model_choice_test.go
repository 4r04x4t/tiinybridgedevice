package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"testing"
)

// imageChoiceDevice lists running vision/OCR models ahead of a text-to-image
// model that is not running, and records the model each image request names.
func imageChoiceDevice(mu *sync.Mutex, models *[]string) *http.Client {
	return tgMediaDevice(map[string]func(*http.Request) (*http.Response, error){
		"/api/v1/models": func(req *http.Request) (*http.Response, error) {
			return telegramHTTPResponse(req, `{"data":[
				{"fullname":"vision-model","type":"image-to-text","status":"running"},
				{"fullname":"ocr-model","type":"image-text-to-text","status":"running"},
				{"fullname":"image-model","type":"text-to-image","status":"stopped"}
			]}`), nil
		},
		"/v1/images/generations": func(req *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(req.Body)
			var body struct {
				Model string `json:"model"`
			}
			_ = json.Unmarshal(raw, &body)
			mu.Lock()
			*models = append(*models, body.Model)
			mu.Unlock()
			return telegramHTTPResponse(req, `{"data":[{"b64_json":"aW1n"}]}`), nil
		},
	})
}

func assertImageModels(t *testing.T, mu *sync.Mutex, models *[]string) {
	t.Helper()
	mu.Lock()
	defer mu.Unlock()
	if len(*models) != 1 || (*models)[0] != "image-model" {
		t.Fatalf("image requests named models %q, want [image-model]", *models)
	}
}

func TestMCPGenerateImagePicksATextToImageModel(t *testing.T) {
	var mu sync.Mutex
	var models []string
	bridge := newTelegramMediaBridge(t, imageChoiceDevice(&mu, &models))

	result := bridge.executeMCPGenerateImage(context.Background(), map[string]any{"prompt": "a router"})

	if isErr, _ := result["isError"].(bool); isErr {
		t.Fatalf("result = %v", result)
	}
	assertImageModels(t, &mu, &models)
}

func TestPipelineImageStepPicksATextToImageModel(t *testing.T) {
	var mu sync.Mutex
	var models []string
	bridge := newTelegramMediaBridge(t, imageChoiceDevice(&mu, &models))

	_, err := bridge.executePipeline(context.Background(), []PipelineStep{{Kind: "image", Prompt: "{{input}}"}}, "a router", "")

	if err != nil {
		t.Fatalf("pipeline: %v", err)
	}
	assertImageModels(t, &mu, &models)
}
