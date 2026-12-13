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
	maxResponseBytes = 16 << 20

	opStatus        = "status"
	opPolicyGet     = "policy.get"
	opPolicyPreview = "policy.preview"
	opPolicyApply   = "policy.apply"
)

// wireRequest keeps the legacy archive/status fields at the top level so old
// clients remain compatible. Management operations set Op and never set any
// legacy field.
type wireRequest struct {
	Op      string  `json:"op,omitempty"`
	Task    string  `json:"task,omitempty"`
	Backend string  `json:"backend,omitempty"`
	Name    string  `json:"name,omitempty"`
	SHA256  string  `json:"sha256,omitempty"`
	Size    int64   `json:"size,omitempty"`
	Policy  *Policy `json:"policy,omitempty"`

	hasLegacyFields bool
}

func (r *wireRequest) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if fields == nil {
		return errors.New("request must be an object")
	}
	allowed := map[string]struct{}{
		"op": {}, "task": {}, "backend": {}, "name": {},
		"sha256": {}, "size": {}, "policy": {},
	}
	for key := range fields {
		if _, present := allowed[key]; !present {
			return errors.New("unknown request field")
		}
	}
	var decoded struct {
		Op      string  `json:"op,omitempty"`
		Task    string  `json:"task"`
		Backend string  `json:"backend"`
		Name    string  `json:"name"`
		SHA256  string  `json:"sha256"`
		Size    int64   `json:"size"`
		Policy  *Policy `json:"policy,omitempty"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&decoded); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return errors.New("malformed request")
	}
	*r = wireRequest{
		Op:              decoded.Op,
		Task:            decoded.Task,
		Backend:         decoded.Backend,
		Name:            decoded.Name,
		SHA256:          decoded.SHA256,
		Size:            decoded.Size,
		Policy:          decoded.Policy,
		hasLegacyFields: hasAny(fields, "task", "backend", "name", "sha256", "size"),
	}
	return nil
}

func hasAny(fields map[string]json.RawMessage, names ...string) bool {
	for _, name := range names {
		if _, present := fields[name]; present {
			return true
		}
	}
	return false
}

func (r wireRequest) archiveRequest() Request {
	return Request{
		Task:    r.Task,
		Backend: r.Backend,
		Name:    r.Name,
		SHA256:  r.SHA256,
		Size:    r.Size,
	}
}

func (r wireRequest) managementOnly() bool {
	return !r.hasLegacyFields && r.Task == "" && r.Backend == "" && r.Name == "" && r.SHA256 == "" && r.Size == 0
}

type wireResponse struct {
	OK      bool           `json:"ok"`
	Result  string         `json:"result,omitempty"`
	Status  *StatusReport  `json:"status,omitempty"`
	Policy  *PolicyView    `json:"policy,omitempty"`
	Preview *PolicyPreview `json:"preview,omitempty"`
	Error   string         `json:"error,omitempty"`
}

func encodeJSON(w io.Writer, value any) error {
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	return encoder.Encode(value)
}

func encodeRequest(w io.Writer, r Request) error {
	return encodeJSON(w, r)
}

func encodeOpRequest(w io.Writer, op string) error {
	return encodeJSON(w, wireRequest{Op: op})
}

func encodePolicyRequest(w io.Writer, op string, policy Policy) error {
	return encodeJSON(w, wireRequest{Op: op, Policy: &policy})
}

func decodeRequest(r io.Reader) (wireRequest, error) {
	line, err := readLine(r, maxRequestBytes)
	if err != nil {
		return wireRequest{}, errors.New("malformed request")
	}
	return decodeJSON[wireRequest](line, "malformed request")
}

func encodeResponse(w io.Writer, response wireResponse) error {
	return encodeJSON(w, response)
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
