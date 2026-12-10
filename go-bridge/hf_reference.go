package main

import (
	"regexp"
	"strings"
)

// Users paste HuggingFace references in many forms: hf.co/owner/repo:Q4_K_M,
// https://huggingface.co/owner/repo, or a link to a page or file inside the
// repository (tree/main, blob/main/<file>.gguf, raw/..., resolve/...).

var (
	hfReferenceHosts = []string{"huggingface.co/", "www.huggingface.co/", "hf.co/"}
	hfQuantLabelRe   = regexp.MustCompile(`^(i?q\d[a-z0-9_]*|f16|f32|bf16)$`)
)

// parseHFReference returns "owner/repo" (with a ":tag" when the reference
// had one) and the quantisation named by a linked single-file GGUF, if it is
// clear. ok is false when raw is not a HuggingFace reference.
func parseHFReference(raw string) (repo, quant string, ok bool) {
	ref := strings.TrimSpace(raw)
	ref, _, _ = strings.Cut(ref, "#")
	ref, _, _ = strings.Cut(ref, "?")
	ref = strings.TrimPrefix(strings.TrimPrefix(ref, "https://"), "http://")
	host := ""
	for _, candidate := range hfReferenceHosts {
		if len(ref) >= len(candidate) && strings.EqualFold(ref[:len(candidate)], candidate) {
			host = candidate
			break
		}
	}
	if host == "" {
		return "", "", false
	}
	parts := strings.Split(strings.Trim(ref[len(host):], "/"), "/")
	if len(parts) < 2 {
		return "", "", false
	}
	repo = parts[0] + "/" + parts[1]
	if name, _, _ := strings.Cut(repo, ":"); !validHFRepoID(name) {
		return "", "", false
	}
	if last := parts[len(parts)-1]; len(parts) > 2 && strings.HasSuffix(strings.ToLower(last), ".gguf") {
		if label := hfQuantLabel(last); hfQuantLabelRe.MatchString(label) {
			quant = strings.ToUpper(label)
		}
	}
	return repo, quant, true
}

// looksLikeHFReference reports whether raw names HuggingFace at all, so a
// malformed reference is refused instead of being sent on as a model name.
func looksLikeHFReference(raw string) bool {
	low := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(low, "hf.co/") || strings.Contains(low, "huggingface.co/") || strings.Contains(low, "://hf.co/")
}

// hfSearchQuery turns a pasted reference into the "owner/repo" to search for;
// any other text is searched for as it is.
func hfSearchQuery(q string) string {
	if repo, _, ok := parseHFReference(q); ok {
		name, _, _ := strings.Cut(repo, ":")
		return name
	}
	return q
}
