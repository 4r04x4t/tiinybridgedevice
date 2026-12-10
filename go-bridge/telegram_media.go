package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Memory bounds for Telegram media. The router has about 14 MiB of Go heap,
// so media is streamed between Telegram and the device through small copy
// buffers; only the short JSON replies are ever held in memory.
const (
	tgMaxAudioBytes       = 8 << 20   // voice or audio sent to ASR (streamed)
	tgMaxPhotoBytes       = 2 << 20   // photo sent to the vision model (streamed as base64)
	tgMaxSpeechBytes      = 8 << 20   // TTS audio sent to the chat (streamed)
	tgMaxImageReplyBytes  = 8 << 20   // image generation reply (streamed, base64 inside JSON)
	tgMaxForwardDocBytes  = 128 << 10 // forwarded text document (read into memory, cut here)
	tgForwardTextLimit    = 32 << 10  // forwarded text handed to the model or the Vault
	tgMaxDeviceReplyBytes = 256 << 10 // device JSON reply kept in memory by the bot
	tgMaxChatReplyBytes   = 1 << 20   // chat completion kept in memory by the MCP chat tools
	tgMaxFileInfoBytes    = 16 << 10  // Telegram getFile reply
	tgMaxErrorDetailBytes = 2 << 10   // error body quoted in a chat message
	tgMaxCaptionUnits     = 1024      // Telegram caption limit, in UTF-16 units
)

// tgTooLargeError reports media over one of the limits above.
type tgTooLargeError struct {
	limit int64
}

func (e *tgTooLargeError) Error() string {
	return "file is larger than " + tgByteSize(e.limit)
}

func tgByteSize(n int64) string {
	if n >= 1<<20 && n%(1<<20) == 0 {
		return strconv.FormatInt(n>>20, 10) + " MiB"
	}
	return strconv.FormatInt(n>>10, 10) + " KiB"
}

// tgMediaErrorText renders a media error for the chat. Only the size refusal
// is the bot's own text and is translated; device errors stay as they are.
func tgMediaErrorText(ctx context.Context, err error) string {
	var tooLarge *tgTooLargeError
	if errors.As(err, &tooLarge) {
		return trCtx(ctx, "telegram.file_too_large", "limit", tgByteSize(tooLarge.limit))
	}
	return err.Error()
}

// tgCappedReader passes at most limit bytes through and then fails with a
// tgTooLargeError, so an oversized stream is refused instead of being cut
// silently. A limit of 0 means the caller bounds its own read.
type tgCappedReader struct {
	src   io.Reader
	limit int64
	read  int64
}

func (r *tgCappedReader) Read(p []byte) (int, error) {
	if r.limit <= 0 {
		return r.src.Read(p)
	}
	if r.read >= r.limit {
		// Tell a stream that ends exactly at the limit from a longer one.
		var probe [1]byte
		if n, err := r.src.Read(probe[:]); n == 0 {
			return 0, err
		}
		return 0, &tgTooLargeError{limit: r.limit}
	}
	if int64(len(p)) > r.limit-r.read {
		p = p[:r.limit-r.read]
	}
	n, err := r.src.Read(p)
	r.read += int64(n)
	return n, err
}

// tgBoundedSource caps a stream of a declared size (<= 0 when unknown). It
// returns the size as -1 when unknown, and refuses a stream that is already
// known to be over the limit.
func tgBoundedSource(src io.Reader, declared, limit int64) (io.Reader, int64, error) {
	if declared <= 0 {
		declared = -1
	}
	if limit > 0 && declared > limit {
		return nil, 0, &tgTooLargeError{limit: limit}
	}
	return &tgCappedReader{src: src, limit: limit}, declared, nil
}

type tgFileStream struct {
	io.Reader
	body io.Closer
}

func (f tgFileStream) Close() error { return f.body.Close() }

// tgFilePath asks Telegram where a file can be downloaded and how large it is
// (0 when Telegram does not say).
func (b *Bridge) tgFilePath(ctx context.Context, tgClient *http.Client, fileID string) (string, int64, error) {
	u := fmt.Sprintf("%s/bot%s/getFile?file_id=%s", telegramAPIBase, b.cfg.TGToken, url.QueryEscape(fileID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", 0, err
	}
	resp, err := tgClient.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	var info struct {
		OK     bool `json:"ok"`
		Result struct {
			FilePath string `json:"file_path"`
			FileSize int64  `json:"file_size"`
		} `json:"result"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, tgMaxFileInfoBytes)).Decode(&info); err != nil || !info.OK || info.Result.FilePath == "" {
		return "", 0, fmt.Errorf("telegram getFile failed")
	}
	return info.Result.FilePath, info.Result.FileSize, nil
}

// tgStreamingClient returns the client without its overall timeout. A streamed
// transfer lasts as long as its source or its receiver needs, so it is bounded
// by the deadline of the update being handled and not by the short timeout
// meant for ordinary Bot API calls.
func tgStreamingClient(client *http.Client) *http.Client {
	streaming := *client
	streaming.Timeout = 0
	return &streaming
}

// tgOpenFile opens a Telegram file for streaming and returns its size (-1
// when unknown). A file over limit is refused: at once when Telegram reports
// its size, otherwise while it is read. The caller closes the stream.
func (b *Bridge) tgOpenFile(ctx context.Context, tgClient *http.Client, fileID string, limit int64) (io.ReadCloser, int64, error) {
	path, size, err := b.tgFilePath(ctx, tgClient, fileID)
	if err != nil {
		return nil, 0, err
	}
	if limit > 0 && size > limit {
		return nil, 0, &tgTooLargeError{limit: limit}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/file/bot%s/%s", telegramAPIBase, b.cfg.TGToken, path), nil)
	if err != nil {
		return nil, 0, err
	}
	resp, err := tgStreamingClient(tgClient).Do(req)
	if err != nil {
		return nil, 0, err
	}
	if resp.StatusCode >= http.StatusBadRequest {
		_ = resp.Body.Close()
		return nil, 0, fmt.Errorf("telegram file download failed: HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > 0 {
		size = resp.ContentLength
	}
	src, size, err := tgBoundedSource(resp.Body, size, limit)
	if err != nil {
		_ = resp.Body.Close()
		return nil, 0, err
	}
	return tgFileStream{Reader: src, body: resp.Body}, size, nil
}

// tgDownloadFile reads a small Telegram file into memory. At most
// tgMaxForwardDocBytes are kept (a longer file is cut there), so it is only
// for text documents; media is streamed with tgOpenFile.
func (b *Bridge) tgDownloadFile(ctx context.Context, tgClient *http.Client, fileID string) ([]byte, error) {
	file, _, err := b.tgOpenFile(ctx, tgClient, fileID, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, tgMaxForwardDocBytes))
}

// tgPickPhoto returns the largest photo size within the limit. Telegram lists
// the sizes in ascending order. When none fits, the largest is returned so
// that the download refuses it with the limit in the message.
func tgPickPhoto(sizes []tgPhotoSize, limit int64) string {
	if len(sizes) == 0 {
		return ""
	}
	for i := len(sizes) - 1; i >= 0; i-- {
		if int64(sizes[i].FileSize) <= limit {
			return sizes[i].FileID
		}
	}
	return sizes[len(sizes)-1].FileID
}

// tgStreamBody is a request body produced on the fly by a writer goroutine,
// so the payload is never held in memory.
type tgStreamBody struct {
	reader      *io.PipeReader
	contentType string
	length      int64 // -1 when unknown; the request is then sent chunked
	done        chan error
}

// finish stops the writer and returns the error it met while producing the
// body (io.ErrClosedPipe when the receiver stopped reading first). It must be
// called once, after the request, or the writer goroutine would block.
func (s *tgStreamBody) finish() error {
	_ = s.reader.Close()
	return <-s.done
}

// tgStreamError picks the error to report for a streamed request: what broke
// the source of the stream if anything did, else the error of the request.
func tgStreamError(streamErr, requestErr error) error {
	if streamErr != nil && !errors.Is(streamErr, io.ErrClosedPipe) {
		return streamErr
	}
	return requestErr
}

func (b *Bridge) tgStartStream(contentType string, length int64, write func(io.Writer) error) *tgStreamBody {
	reader, writer := io.Pipe()
	body := &tgStreamBody{reader: reader, contentType: contentType, length: length, done: make(chan error, 1)}
	b.goSafe("telegram-stream-body", func() {
		err := write(writer)
		_ = writer.CloseWithError(err)
		body.done <- err
	}, GoSafeOptions{OnPanic: func(recovered any) {
		err := fmt.Errorf("stream body panic: %v", recovered)
		_ = writer.CloseWithError(err)
		body.done <- err
	}})
	return body
}

// tgUpload describes a multipart form with one file part read from src.
type tgUpload struct {
	fields    [][2]string
	fileField string
	fileName  string
	src       io.Reader
	size      int64 // -1 when unknown
}

func (up tgUpload) write(w io.Writer, boundary string, src io.Reader) error {
	form := multipart.NewWriter(w)
	if err := form.SetBoundary(boundary); err != nil {
		return err
	}
	for _, field := range up.fields {
		if err := form.WriteField(field[0], field[1]); err != nil {
			return err
		}
	}
	part, err := form.CreateFormFile(up.fileField, up.fileName)
	if err != nil {
		return err
	}
	if _, err := io.Copy(part, src); err != nil {
		return err
	}
	return form.Close()
}

type tgByteCounter int64

func (c *tgByteCounter) Write(p []byte) (int, error) {
	*c += tgByteCounter(len(p))
	return len(p), nil
}

// tgMultipartStream streams the form through a pipe. When the file size is
// known the total length is computed up front (form overhead plus file), so
// the receiver gets a Content-Length instead of chunked encoding.
func (b *Bridge) tgMultipartStream(up tgUpload) *tgStreamBody {
	head := multipart.NewWriter(io.Discard)
	boundary := head.Boundary()
	length := int64(-1)
	if up.size >= 0 {
		var overhead tgByteCounter
		if up.write(&overhead, boundary, strings.NewReader("")) == nil {
			length = int64(overhead) + up.size
		}
	}
	return b.tgStartStream(head.FormDataContentType(), length, func(w io.Writer) error {
		return up.write(w, boundary, up.src)
	})
}

// tgVisionStream streams a chat completion request whose image is base64
// encoded on the fly, so neither the photo nor its encoding is held in memory.
func (b *Bridge) tgVisionStream(model, prompt string, photo io.Reader, size int64) *tgStreamBody {
	modelJSON, _ := json.Marshal(model)
	promptJSON, _ := json.Marshal(prompt)
	prefix := `{"model":` + string(modelJSON) + `,"stream":false,"messages":[{"role":"user","content":[` +
		`{"type":"text","text":` + string(promptJSON) + `},` +
		`{"type":"image_url","image_url":{"url":"data:image/jpeg;base64,`
	const suffix = `"}}]}]}`
	length := int64(-1)
	if size >= 0 {
		length = int64(len(prefix)+len(suffix)) + int64(base64.StdEncoding.EncodedLen(int(size)))
	}
	return b.tgStartStream("application/json", length, func(w io.Writer) error {
		if _, err := io.WriteString(w, prefix); err != nil {
			return err
		}
		encoder := base64.NewEncoder(base64.StdEncoding, w)
		if _, err := io.Copy(encoder, photo); err != nil {
			return err
		}
		if err := encoder.Close(); err != nil {
			return err
		}
		_, err := io.WriteString(w, suffix)
		return err
	})
}

// tgPostStream posts a streamed body to the device and returns the status and
// the reply. A reply over tgMaxDeviceReplyBytes is an error.
func (b *Bridge) tgPostStream(ctx context.Context, base *url.URL, path, host string, body *tgStreamBody) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, joinUpstreamURL(base, path, ""), body.reader)
	if err != nil {
		_ = body.finish()
		return 0, nil, err
	}
	req.Host = host
	if body.length > 0 {
		req.ContentLength = body.length
	}
	req.Header.Set("Content-Type", body.contentType)
	if tok := b.auth.Get(); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := b.httpClient.Do(req)
	streamErr := tgStreamError(body.finish(), nil)
	if err != nil {
		return 0, nil, tgStreamError(streamErr, err)
	}
	defer resp.Body.Close()
	raw, err := tgReadBounded(resp.Body, tgMaxDeviceReplyBytes)
	if streamErr != nil {
		return resp.StatusCode, raw, streamErr
	}
	return resp.StatusCode, raw, err
}

// tgOpenAIBase is the device address the bot uses for OpenAI-style calls.
func (b *Bridge) tgOpenAIBase() *url.URL {
	if active := b.activeDeviceURL(); active != nil {
		return active
	}
	return b.openaiURL
}

// tgSendMedia uploads one streamed file to the chat (sendPhoto, sendAudio).
func (b *Bridge) tgSendMedia(ctx context.Context, tgClient *http.Client, method string, up tgUpload) error {
	body := b.tgMultipartStream(up)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("%s/bot%s/%s", telegramAPIBase, b.cfg.TGToken, method), body.reader)
	if err != nil {
		_ = body.finish()
		return err
	}
	if body.length > 0 {
		req.ContentLength = body.length
	}
	req.Header.Set("Content-Type", body.contentType)
	resp, err := tgStreamingClient(tgClient).Do(req)
	streamErr := tgStreamError(body.finish(), nil)
	if err != nil {
		return tgStreamError(streamErr, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, tgMaxErrorDetailBytes))
	if streamErr != nil {
		return streamErr
	}
	if resp.StatusCode >= http.StatusBadRequest {
		return fmt.Errorf("Telegram %s failed: HTTP %d", method, resp.StatusCode)
	}
	return nil
}

func (b *Bridge) tgHandlePhoto(ctx context.Context, tgClient *http.Client, chatID int64, fileID, caption string) {
	text, err := b.tgExtractPhoto(ctx, tgClient, fileID, caption)
	if err != nil {
		b.tgReply(ctx, tgClient, chatID, tgMediaErrorText(ctx, err))
		return
	}
	b.tgReply(ctx, tgClient, chatID, text)
}

func (b *Bridge) tgHandleAudio(ctx context.Context, tgClient *http.Client, chatID int64, fileID, filename string) {
	text, err := b.tgTranscribeAudio(ctx, tgClient, fileID, filename)
	if err != nil {
		b.tgReply(ctx, tgClient, chatID, tgMediaErrorText(ctx, err))
		return
	}
	b.tgReply(ctx, tgClient, chatID, text)
}

func (b *Bridge) tgTranscribeAudio(ctx context.Context, tgClient *http.Client, fileID, filename string) (string, error) {
	asrModel := b.pickInstalledModelByType(ctx, "asr")
	if asrModel == "" {
		return "", fmt.Errorf("no ASR model installed on Tiiny")
	}
	b.ensureModelRunning(ctx, asrModel)
	audio, size, err := b.tgOpenFile(ctx, tgClient, fileID, tgMaxAudioBytes)
	if err != nil {
		return "", fmt.Errorf("audio download error: %w", err)
	}
	defer audio.Close()
	body := b.tgMultipartStream(tgUpload{
		fields: [][2]string{{"model", asrModel}}, fileField: "file", fileName: filename, src: audio, size: size,
	})
	code, raw, err := b.tgPostStream(ctx, b.tgOpenAIBase(), "/v1/audio/transcriptions", b.openaiURL.Host, body)
	if err != nil {
		return "", fmt.Errorf("ASR error: %w", err)
	}
	return tgTranscriptFromReply(ctx, code, raw)
}

// tgTranscriptFromReply takes the transcript out of a device reply. An error
// status, a reply without a "text" field or an empty transcript is a
// translated error, so a device error is never handed on as the transcript.
func tgTranscriptFromReply(ctx context.Context, code int, raw []byte) (string, error) {
	var out struct {
		Text *string `json:"text"`
	}
	if code < http.StatusBadRequest && json.Unmarshal(raw, &out) == nil && out.Text != nil {
		if text := strings.TrimSpace(*out.Text); text != "" {
			return text, nil
		}
		return "", errors.New(trCtx(ctx, "telegram.asr_empty"))
	}
	detail := limitForwardText(strings.TrimSpace(string(raw)), tgMaxErrorDetailBytes)
	return "", errors.New(trCtx(ctx, "telegram.asr_error", "code", strconv.Itoa(code), "detail", detail))
}

func (b *Bridge) tgExtractPhoto(ctx context.Context, tgClient *http.Client, fileID, prompt string) (string, error) {
	ocrModel := b.pickInstalledModelByType(ctx, "image-text-to-text", "image-to-text")
	if ocrModel == "" {
		return "", fmt.Errorf("no vision/OCR model installed on Tiiny")
	}
	b.ensureModelRunning(ctx, ocrModel)
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		prompt = "Extract all text from this image accurately, or describe it concisely."
	}
	photo, size, err := b.tgOpenFile(ctx, tgClient, fileID, tgMaxPhotoBytes)
	if err != nil {
		return "", fmt.Errorf("photo download error: %w", err)
	}
	defer photo.Close()
	body := b.tgVisionStream(ocrModel, prompt, photo, size)
	code, raw, err := b.tgPostStream(ctx, b.tgOpenAIBase(), "/v1/chat/completions", b.openaiURL.Host, body)
	var tooLarge *tgTooLargeError
	if errors.As(err, &tooLarge) {
		return "", err
	}
	if err != nil || code >= http.StatusBadRequest {
		return "", fmt.Errorf("OCR error (http=%d err=%v): %s", code, err, strings.TrimSpace(string(raw)))
	}
	if content := extractChatContent(raw); content != "" {
		return content, nil
	}
	return strings.TrimSpace(string(raw)), nil
}

// tgDeviceFailure reports whether a device call failed, with the status and a
// short quote of the error body. It closes the reply of a failed call.
func tgDeviceFailure(resp *http.Response, err error) (int, string, bool) {
	if err != nil {
		return 0, "", true
	}
	if resp.StatusCode < http.StatusBadRequest {
		return resp.StatusCode, "", false
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, tgMaxErrorDetailBytes))
	return resp.StatusCode, strings.TrimSpace(string(raw)), true
}

func (b *Bridge) tgGenerateTTS(ctx context.Context, tgClient *http.Client, chatID int64, text string) {
	if text == "" {
		b.tgReply(ctx, tgClient, chatID, tgUsageFor(ctx, "/tts"))
		return
	}
	ttsModel := b.pickInstalledModelByType(ctx, "text-to-speech", "tts")
	if ttsModel == "" {
		b.tgReply(ctx, tgClient, chatID, trCtx(ctx, "telegram.no_tts_model"))
		return
	}
	b.ensureModelRunning(ctx, ttsModel)
	ttsPayload := map[string]any{"model": ttsModel, "input": text}
	if !isBaseTTSModel(ttsModel) {
		ttsPayload["voice"] = "alloy"
	}
	body, _ := json.Marshal(ttsPayload)
	resp, err := b.tgDeviceResponse(ctx, http.MethodPost, "/v1/audio/speech", "", b.openaiURL.Host, body)
	if code, detail, failed := tgDeviceFailure(resp, err); failed {
		b.tgReply(ctx, tgClient, chatID, trCtx(ctx, "telegram.tts_error", "code", strconv.Itoa(code), "error", tgErrText(err), "detail", detail))
		return
	}
	defer resp.Body.Close()
	speech, size, err := tgBoundedSource(resp.Body, resp.ContentLength, tgMaxSpeechBytes)
	if err == nil {
		err = b.tgSendMedia(ctx, tgClient, "sendAudio", tgUpload{
			fields: [][2]string{{"chat_id", strconv.FormatInt(chatID, 10)}}, fileField: "audio", fileName: "speech.wav", src: speech, size: size,
		})
	}
	if err != nil {
		b.tgReply(ctx, tgClient, chatID, trCtx(ctx, "telegram.error", "error", tgMediaErrorText(ctx, err)))
	}
}

// pickImageGenerationModel picks an installed image generation model. The
// device types those "text-to-image"; a looser keyword such as "image" would
// also match the vision/OCR types "image-to-text" and "image-text-to-text".
func (b *Bridge) pickImageGenerationModel(ctx context.Context) string {
	return b.pickInstalledModelByType(ctx, "text-to-image")
}

func (b *Bridge) tgGenerateImage(ctx context.Context, tgClient *http.Client, chatID int64, prompt string) {
	imgModel := b.pickImageGenerationModel(ctx)
	if imgModel == "" {
		b.tgReply(ctx, tgClient, chatID, trCtx(ctx, "telegram.no_image_model"))
		return
	}
	b.ensureModelRunning(ctx, imgModel)
	body, _ := json.Marshal(map[string]any{
		"model": imgModel, "prompt": prompt, "size": "512x512", "response_format": "b64_json",
	})
	resp, err := b.tgDeviceResponse(ctx, http.MethodPost, "/v1/images/generations", "", b.openaiURL.Host, body)
	if code, detail, failed := tgDeviceFailure(resp, err); failed {
		b.tgReply(ctx, tgClient, chatID, trCtx(ctx, "telegram.image_error", "code", strconv.Itoa(code), "error", tgErrText(err), "detail", detail))
		return
	}
	defer resp.Body.Close()
	image, head, found := tgImageFromReply(resp.Body)
	if !found {
		b.tgReply(ctx, tgClient, chatID, trCtx(ctx, "telegram.image_response", "detail", head))
		return
	}
	err = b.tgSendMedia(ctx, tgClient, "sendPhoto", tgUpload{
		fields:    [][2]string{{"chat_id", strconv.FormatInt(chatID, 10)}, {"caption", splitTelegramChunks(prompt, tgMaxCaptionUnits)[0]}},
		fileField: "photo", fileName: "tiiny.png", src: image, size: -1,
	})
	var corrupt base64.CorruptInputError
	switch {
	case errors.As(err, &corrupt):
		b.tgReply(ctx, tgClient, chatID, trCtx(ctx, "telegram.image_decode_error", "error", err.Error()))
	case err != nil:
		b.tgReply(ctx, tgClient, chatID, trCtx(ctx, "telegram.error", "error", tgMediaErrorText(ctx, err)))
	}
}

// tgHeadBuffer keeps the first max bytes written to it and drops the rest.
type tgHeadBuffer struct {
	kept []byte
	max  int
}

func (h *tgHeadBuffer) Write(p []byte) (int, error) {
	if room := h.max - len(h.kept); room > 0 {
		h.kept = append(h.kept, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

// tgImageFromReply finds the first "b64_json" string in an image generation
// reply and returns a reader of the decoded image, without holding the reply
// in memory. When there is no image it returns the start of the reply.
func tgImageFromReply(reply io.Reader) (io.Reader, string, bool) {
	head := &tgHeadBuffer{max: 512}
	capped := &tgCappedReader{src: reply, limit: tgMaxImageReplyBytes}
	scanner := bufio.NewReaderSize(io.TeeReader(capped, head), 4096)
	if !tgSeekJSONString(scanner, "b64_json") {
		return nil, strings.TrimSpace(string(head.kept)), false
	}
	if next, _ := scanner.Peek(1); len(next) == 0 || next[0] == '"' {
		_, _ = io.Copy(io.Discard, io.LimitReader(scanner, int64(head.max)))
		return nil, strings.TrimSpace(string(head.kept)), false
	}
	return base64.NewDecoder(base64.StdEncoding, &tgJSONStringReader{src: scanner}), "", true
}

// tgSeekJSONString reads r up to and including the opening quote of the first
// string value named key. Inside another string the quotes around the same
// text are escaped, so a mention of the key in a value cannot match.
func tgSeekJSONString(r *bufio.Reader, key string) bool {
	pattern := `"` + key + `"`
	matched := 0
	for matched < len(pattern) {
		c, err := r.ReadByte()
		switch {
		case err != nil:
			return false
		case c == pattern[matched]:
			matched++
		case c == pattern[0]:
			matched = 1
		default:
			matched = 0
		}
	}
	sawColon := false
	for {
		c, err := r.ReadByte()
		switch {
		case err != nil:
			return false
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
		case c == ':' && !sawColon:
			sawColon = true
		default:
			return c == '"' && sawColon
		}
	}
}

// tgJSONStringReader reads the rest of a JSON string up to its closing quote.
// It drops backslashes, which is enough for base64 text: the only escape a
// JSON encoder may apply to it is "\/".
type tgJSONStringReader struct {
	src  *bufio.Reader
	done bool
}

func (s *tgJSONStringReader) Read(p []byte) (int, error) {
	n := 0
	for n < len(p) && !s.done {
		c, err := s.src.ReadByte()
		switch {
		case err == io.EOF:
			return n, io.ErrUnexpectedEOF
		case err != nil:
			return n, err
		case c == '"':
			s.done = true
		case c != '\\':
			p[n] = c
			n++
		}
	}
	if n == 0 && s.done {
		return 0, io.EOF
	}
	return n, nil
}
