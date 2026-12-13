package storage

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

const (
	maxRequestBytes  = 64 << 10
	maxResponseBytes = 128 << 10
)

type wireResponse struct {
	OK     bool   `json:"ok"`
	Result string `json:"result,omitempty"`
	Error  string `json:"error,omitempty"`
}

func encodeRequest(w io.Writer, r Request) error {
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	return encoder.Encode(r)
}

func decodeRequest(r io.Reader) (Request, error) {
	line, err := readLine(r, maxRequestBytes)
	if err != nil {
		return Request{}, errors.New("malformed request")
	}
	return decodeJSON[Request](line, "malformed request")
}

func encodeResponse(w io.Writer, response wireResponse) error {
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	return encoder.Encode(response)
}

func decodeResponse(r io.Reader) (wireResponse, error) {
	line, err := readLine(r, maxResponseBytes)
	if err != nil {
		return wireResponse{}, errors.New("malformed agent response")
	}
	return decodeJSON[wireResponse](line, "malformed agent response")
}

// readLine frames exactly one newline-terminated JSON value. Waiting for EOF
// on a live socket would stall until the read deadline.
func readLine(r io.Reader, limit int) ([]byte, error) {
	reader := bufio.NewReader(io.LimitReader(r, int64(limit)+2))
	line, err := reader.ReadBytes('\n')
	if err != nil {
		return nil, err
	}
	if len(line) > limit+1 {
		return nil, errors.New("message too large")
	}
	line = bytes.TrimSuffix(line, []byte("\n"))
	line = bytes.TrimSuffix(line, []byte("\r"))
	if len(line) == 0 {
		return nil, errors.New("empty message")
	}
	return line, nil
}

func decodeJSON[T any](data []byte, failure string) (T, error) {
	var value T
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return value, errors.New(failure)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return value, errors.New(failure)
	}
	return value, nil
}
