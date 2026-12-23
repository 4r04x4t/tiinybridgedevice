package main

import (
	"bytes"
	"encoding/json"
)

// maxHFPullLineBytes bounds what hfPullProgress holds of one line.
const maxHFPullLineBytes = 64 << 10

// hfPullProgress follows the NDJSON progress of a streamed pull written to
// it. Ollama answers such a pull with 200 before the download starts, so a
// failure shows only as an "error" line or as an end without "success". It
// keeps the preflight note and the last line, not the log: a long download
// writes many MB of it.
type hfPullProgress struct {
	line       []byte // the unfinished line
	note, last []byte
	status     string
	failed     bool
	onStatus   func(status string) // optional: called for each new status
}

func (p *hfPullProgress) Write(chunk []byte) (int, error) {
	for rest := chunk; len(rest) > 0; {
		part, tail, ended := bytes.Cut(rest, []byte("\n"))
		p.line = append(p.line, part[:min(len(part), maxHFPullLineBytes-len(p.line))]...)
		if ended {
			p.endLine()
		}
		rest = tail
	}
	return len(chunk), nil
}

// endLine reads the held line. Call it once more after the last write: the
// final line may come without a line break.
func (p *hfPullProgress) endLine() {
	line := bytes.TrimSpace(p.line)
	p.line = p.line[:0]
	if len(line) == 0 || p.failed {
		return
	}
	var event struct {
		Status    string          `json:"status"`
		Error     json.RawMessage `json:"error"`
		Preflight string          `json:"preflight"`
	}
	_ = json.Unmarshal(line, &event) // a line that is not JSON has no status
	if p.onStatus != nil && event.Status != "" && event.Status != p.status {
		p.onStatus(event.Status)
	}
	if event.Preflight != "" {
		p.note = append(p.note[:0], line...)
		return
	}
	p.last = append(p.last[:0], line...)
	p.status = event.Status
	p.failed = openAIStreamErrorMessage(event.Error) != ""
}

// succeeded reports whether Ollama has confirmed the whole pull.
func (p *hfPullProgress) succeeded() bool { return !p.failed && p.status == "success" }
