package storage

import (
	"strings"
	"testing"
)

func TestRequestValidation(t *testing.T) {
	valid := Request{
		Task:    strings.Repeat("a", 32),
		Backend: "media_1",
		Name:    "video.mp4",
		SHA256:  strings.Repeat("b", 64),
		Size:    42,
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}
	for name, mutate := range map[string]func(*Request){
		"task empty":     func(r *Request) { r.Task = "" },
		"task short":     func(r *Request) { r.Task = "abc" },
		"task uppercase": func(r *Request) { r.Task = strings.Repeat("A", 32) },
		"backend empty":  func(r *Request) { r.Backend = "" },
		"backend slash":  func(r *Request) { r.Backend = "a/b" },
		"name empty":     func(r *Request) { r.Name = "" },
		"name long":      func(r *Request) { r.Name = strings.Repeat("x", 256) },
		"name slash":     func(r *Request) { r.Name = "a/b" },
		"name backslash": func(r *Request) { r.Name = `a\b` },
		"name dot":       func(r *Request) { r.Name = "." },
		"name parent":    func(r *Request) { r.Name = ".." },
		"name control":   func(r *Request) { r.Name = "a\x00b" },
		"name newline":   func(r *Request) { r.Name = "a\nb" },
		"name bidi":      func(r *Request) { r.Name = "a‮b" },
		"sha short":      func(r *Request) { r.SHA256 = "abc" },
		"sha uppercase":  func(r *Request) { r.SHA256 = strings.Repeat("C", 64) },
		"negative size":  func(r *Request) { r.Size = -1 },
	} {
		t.Run(name, func(t *testing.T) {
			request := valid
			mutate(&request)
			if err := request.Validate(); err == nil {
				t.Fatal("invalid request accepted")
			}
		})
	}
}
