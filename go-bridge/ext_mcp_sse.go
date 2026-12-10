package main

import (
	"bufio"
	"errors"
	"io"
	"strings"
)

// readExtSSE reads a Streamable HTTP event stream until the response to id
// arrives. The stream is read up to 128 KiB in total and 64 KiB per event.
// Other messages go to onMessage; responses to other ids are ignored.
func readExtSSE(body io.Reader, id int64, onMessage func(extRPCMessage)) (extRPCMessage, error) {
	limited := &io.LimitedReader{R: body, N: maxExtReplyBytes + 1}
	reader := bufio.NewReaderSize(limited, 4096)
	var data strings.Builder
	for {
		line, readErr := reader.ReadString('\n')
		line = strings.TrimRight(line, "\r\n")
		if line == "" && data.Len() > 0 {
			if msg, done, err := dispatchExtEvent(data.String(), id, onMessage); done || err != nil {
				return msg, err
			}
			data.Reset()
		} else if err := appendExtEventData(&data, line); err != nil {
			return extRPCMessage{}, err
		}
		if readErr != nil {
			return extRPCMessage{}, extSSEEndError(readErr, limited.N)
		}
	}
}

// appendExtEventData joins the data: lines of one event; other fields
// (event:, id:, retry:) and comments are ignored.
func appendExtEventData(data *strings.Builder, line string) error {
	value, ok := strings.CutPrefix(line, "data:")
	if !ok {
		return nil
	}
	value = strings.TrimPrefix(value, " ")
	if data.Len() > 0 {
		data.WriteByte('\n')
	}
	data.WriteString(value)
	if data.Len() > maxExtEventBytes {
		return extUpstream("event larger than %d KiB", maxExtEventBytes/1024)
	}
	return nil
}

// dispatchExtEvent decodes one event. done is true when it is our response.
func dispatchExtEvent(data string, id int64, onMessage func(extRPCMessage)) (extRPCMessage, bool, error) {
	msg, err := decodeExtMessage([]byte(data))
	if err != nil {
		return extRPCMessage{}, false, err
	}
	if msg.Method != "" {
		onMessage(msg)
		return extRPCMessage{}, false, nil
	}
	return msg, extIDEquals(msg.ID, id), nil
}

func extSSEEndError(readErr error, left int64) error {
	if errors.Is(readErr, io.EOF) && left <= 0 {
		return extUpstream("event stream larger than %d KiB", maxExtReplyBytes/1024)
	}
	if errors.Is(readErr, io.EOF) {
		return extUpstream("event stream ended without a reply")
	}
	return extTransportError(readErr, true)
}
