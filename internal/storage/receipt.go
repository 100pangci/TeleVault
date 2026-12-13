package storage

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"
)

const receiptVersion = 1

// receiptFile is unique per staged file and target path. A Task identifies one
// staging directory and may contain multiple album entries, so Task alone is
// not a receipt key; the target path is included so a re-pointed destination
// can never replay a receipt for another directory.
func receiptFile(task, backend, name, targetPath string) string {
	sum := sha256.Sum256([]byte(task + "\x00" + backend + "\x00" + name + "\x00" + targetPath))
	return task + "-" + hex.EncodeToString(sum[:]) + ".json"
}

type receiptVolume struct {
	Number int    `json:"number"`
	Path   string `json:"path"`
	Device uint64 `json:"device"`
	Inode  uint64 `json:"inode"`
}

type receiptMount struct {
	ID     uint64 `json:"id"`
	Point  string `json:"point"`
	Source string `json:"source"`
	FSType string `json:"fs_type"`
}

type receipt struct {
	Version     int            `json:"version"`
	Task        string         `json:"task"`
	Backend     string         `json:"backend"`
	Name        string         `json:"name"`
	SHA256      string         `json:"sha256"`
	Size        int64          `json:"size"`
	Volume      *receiptVolume `json:"volume,omitempty"`
	Mount       receiptMount   `json:"mount"`
	Destination string         `json:"destination"`
	Committed   string         `json:"committed"`
}

func marshalReceipt(value receipt) ([]byte, error) {
	if err := validateReceipt(value); err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

func parseReceipt(data []byte) (receipt, error) {
	var value receipt
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return receipt{}, errors.New("invalid receipt")
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return receipt{}, errors.New("invalid receipt")
	}
	if err := validateReceipt(value); err != nil {
		return receipt{}, err
	}
	return value, nil
}

func validateReceipt(value receipt) error {
	if value.Version != receiptVersion {
		return errors.New("unsupported receipt version")
	}
	if !taskPattern.MatchString(value.Task) ||
		!backendPattern.MatchString(value.Backend) ||
		validateName(value.Name) != nil ||
		!sha256Pattern.MatchString(value.SHA256) ||
		value.Size < 0 ||
		value.Destination == "" ||
		!strings.HasPrefix(value.Destination, "/") {
		return errors.New("invalid receipt fields")
	}
	if _, err := time.Parse(time.RFC3339Nano, value.Committed); err != nil {
		return errors.New("invalid receipt timestamp")
	}
	if value.Volume != nil {
		if value.Volume.Number < 0 || value.Volume.Path == "" || !strings.HasPrefix(value.Volume.Path, "/") {
			return errors.New("invalid receipt volume")
		}
	}
	if value.Mount.Point == "" || !strings.HasPrefix(value.Mount.Point, "/") {
		return errors.New("invalid receipt mount")
	}
	return nil
}

func receiptMatches(value receipt, request Request) bool {
	return value.Task == request.Task &&
		value.Backend == request.Backend &&
		value.Name == request.Name &&
		value.SHA256 == request.SHA256 &&
		value.Size == request.Size
}

// MatchesReceipt refuses malformed responses and receipts belonging to another file.
func MatchesReceipt(data string, request Request) bool {
	value, err := parseReceipt([]byte(data))
	return err == nil && receiptMatches(value, request)
}
