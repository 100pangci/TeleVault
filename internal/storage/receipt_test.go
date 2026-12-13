package storage

import (
	"reflect"
	"strings"
	"testing"
)

func exampleReceipt() receipt {
	task := strings.Repeat("a", 32)
	return receipt{
		Version: receiptVersion,
		Task:    task,
		Backend: "media",
		Name:    "video.mp4",
		SHA256:  strings.Repeat("b", 64),
		Size:    12,
		Mount: receiptMount{
			ID:     23,
			Point:  "/archive/media",
			Source: "/dev/sda1",
			FSType: "ext4",
		},
		Destination: "/archive/media/" + task + "/video.mp4",
		Committed:   "2026-01-02T03:04:05.123456789Z",
	}
}

func TestReceiptFileKey(t *testing.T) {
	task := strings.Repeat("a", 32)
	base := receiptFile(task, "media", "first.txt", "/archive/media")
	if base == receiptFile(task, "media", "second.txt", "/archive/media") {
		t.Fatal("different names share a receipt key")
	}
	if base == receiptFile(task, "other", "first.txt", "/archive/media") {
		t.Fatal("different backends share a receipt key")
	}
	if base == receiptFile(task, "media", "first.txt", "/archive/other") {
		t.Fatal("different target paths share a receipt key")
	}
	if base == receiptFile(strings.Repeat("b", 32), "media", "first.txt", "/archive/media") {
		t.Fatal("different tasks share a receipt key")
	}
	if strings.ContainsAny(base, "/\\\x00") || !strings.HasPrefix(base, task+"-") {
		t.Fatalf("unsafe receipt key: %q", base)
	}
}

func TestReceiptRoundTrip(t *testing.T) {
	value := exampleReceipt()
	data, err := marshalReceipt(value)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := parseReceipt(data)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(parsed, value) {
		t.Fatalf("round trip mismatch: %+v != %+v", parsed, value)
	}
	request := Request{
		Task:    value.Task,
		Backend: value.Backend,
		Name:    value.Name,
		SHA256:  value.SHA256,
		Size:    value.Size,
	}
	if !receiptMatches(parsed, request) {
		t.Fatal("receipt did not match its request")
	}
	request.SHA256 = strings.Repeat("c", 64)
	if receiptMatches(parsed, request) {
		t.Fatal("mismatched receipt accepted")
	}
}

func TestReceiptRejectsInvalid(t *testing.T) {
	value := exampleReceipt()
	for name, mutate := range map[string]func(*receipt){
		"version":     func(r *receipt) { r.Version = 2 },
		"task":        func(r *receipt) { r.Task = "short" },
		"backend":     func(r *receipt) { r.Backend = "a/b" },
		"destination": func(r *receipt) { r.Destination = "relative" },
		"timestamp":   func(r *receipt) { r.Committed = "yesterday" },
		"mount":       func(r *receipt) { r.Mount.Point = "" },
		"volume": func(r *receipt) {
			r.Volume = &receiptVolume{Number: 1, Path: "relative"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			invalid := value
			mutate(&invalid)
			if _, err := marshalReceipt(invalid); err == nil {
				t.Fatal("invalid receipt accepted")
			}
		})
	}
	data, err := marshalReceipt(value)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parseReceipt(append(data, []byte("{}")...)); err == nil {
		t.Fatal("trailing data accepted")
	}
	if _, err := parseReceipt([]byte(`{"version":1,"unknown":true}`)); err == nil {
		t.Fatal("unknown field accepted")
	}
}

func TestWrongReceiptRejected(t *testing.T) {
	if MatchesReceipt("ready", Request{}) || MatchesReceipt(`{"version":1}`, Request{}) {
		t.Fatal("invalid receipt accepted")
	}
}
