package main

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

func tgValidNativeModelID(id string) bool {
	if id == "" || len(id) > 256 || !isValidModelID(id) {
		return false
	}
	for _, part := range strings.Split(id, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func (b *Bridge) tgDeleteNativeModel(ctx context.Context, id string) string {
	if !tgValidNativeModelID(id) {
		return tgUsageFor(ctx, "/model_delete")
	}
	base := b.activeDeviceURL()
	if base == nil {
		return trCtx(ctx, "telegram.control_needs_device")
	}
	target := strings.TrimSuffix(joinUpstreamURL(base, "/api/v1/models/", ""), "/") + "/" + url.PathEscape(id)
	resp, err := b.tgDeviceResponseURL(ctx, http.MethodDelete, target, base.Host, nil)
	if err != nil {
		return trCtx(ctx, "telegram.error", "error", err.Error())
	}
	defer resp.Body.Close()
	return fmt.Sprintf("HTTP %d", resp.StatusCode)
}
