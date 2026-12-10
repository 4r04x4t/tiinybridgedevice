package main

import (
	"net/http"
	"strings"
	"testing"
)

func TestHFSingleModelLookupFindsPulledModel(t *testing.T) {
	fake := &fakeHFDevice{}
	bridge := newFakeHFBridge(t, fake, "", Config{})
	rec := serveBridge(bridge, http.MethodGet, "/v1/models/"+hfTestModel, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"id":"`+hfTestModel+`"`) {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHFSingleModelLookupNotPulledSaysHowToPull(t *testing.T) {
	fake := &fakeHFDevice{}
	bridge := newFakeHFBridge(t, fake, "", Config{})
	rec := serveBridge(bridge, http.MethodGet, "/v1/models/hf.co/o/other:Q8_0", "")
	assertOpenAIErrorReply(t, rec, http.StatusNotFound, "model_not_found")
	assertErrorMentions(t, rec, "hf-pull", "/router/hf/ollama/pull")
}

func TestHFSingleModelLookupSignInFailureIsClear(t *testing.T) {
	fake := &fakeHFDevice{signInStatus: http.StatusUnauthorized}
	bridge := newFakeHFBridge(t, fake, "", Config{})
	rec := serveBridge(bridge, http.MethodGet, "/v1/models/"+hfTestModel, "")
	assertOpenAIErrorReply(t, rec, http.StatusBadGateway, "openwebui_auth_failed")
}
