package main

import (
	"context"
	"fmt"
	"net/http"
	"strings"
)

func (b *Bridge) tgVaultDelete(ctx context.Context, id string) string {
	if id == "" || len(id) > 128 || id == "." || id == ".." || strings.Contains(id, "/") || !isValidModelID(id) {
		return tgUsageFor(ctx, "/vault_delete")
	}
	resp, err := b.tgDeviceResponse(ctx, http.MethodDelete, "/kb/sources/"+id, "", "kb.tiiny.local", nil)
	if err != nil {
		return trCtx(ctx, "telegram.error", "error", err.Error())
	}
	defer resp.Body.Close()
	return fmt.Sprintf("HTTP %d", resp.StatusCode)
}
