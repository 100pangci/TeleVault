package storage

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type handlerFunc func(context.Context, Request) (string, error)

func (f handlerFunc) Handle(ctx context.Context, request Request) (string, error) {
	return f(ctx, request)
}

func startTestServer(t *testing.T, h handler) string {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "agent.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Skipf("Unix sockets are unavailable: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, listener, h) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("server returned: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("server did not stop")
		}
	})
	return socket
}

func TestCallRoundTrip(t *testing.T) {
	socket := startTestServer(t, handlerFunc(func(ctx context.Context, request Request) (string, error) {
		switch {
		case request.Task == strings.Repeat("a", 32) && request.Name != "":
			return `{"version":1,"durable":true}`, nil
		case request.Name == "":
			return statusReady, nil
		default:
			return "", coded(codeUnknown, errors.New("no such backend"))
		}
	}))
	request := Request{
		Task:    strings.Repeat("a", 32),
		Backend: "media",
		Name:    "video.mp4",
		SHA256:  strings.Repeat("b", 64),
		Size:    12,
	}
	receipt, err := Call(context.Background(), socket, request)
	if err != nil || receipt != `{"version":1,"durable":true}` {
		t.Fatalf("receipt=%q err=%v", receipt, err)
	}
	status, err := Call(context.Background(), socket, Request{})
	if err != nil || status != statusReady {
		t.Fatalf("status=%q err=%v", status, err)
	}
	_, err = Call(context.Background(), socket, Request{
		Task:    strings.Repeat("c", 32),
		Backend: "media",
		Name:    "x",
		SHA256:  strings.Repeat("d", 64),
	})
	if err == nil || !strings.Contains(err.Error(), codeUnknown) {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestCallRejectsInvalidRequestBeforeDial(t *testing.T) {
	request := Request{
		Task:    strings.Repeat("A", 32),
		Backend: "media",
		Name:    "x",
		SHA256:  strings.Repeat("b", 64),
	}
	if _, err := Call(context.Background(), "unused.sock", request); err == nil {
		t.Fatal("invalid request accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Call(ctx, "unused.sock", Request{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled call: %v", err)
	}
}

func TestServerRejectsTrailingData(t *testing.T) {
	socket := startTestServer(t, handlerFunc(func(context.Context, Request) (string, error) {
		return statusReady, nil
	}))
	conn, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("{}{}\n")); err != nil {
		t.Fatal(err)
	}
	response, err := decodeResponse(conn)
	if err != nil {
		t.Fatal(err)
	}
	if response.OK || !strings.Contains(response.Error, "invalid request") {
		t.Fatalf("unexpected response: %+v", response)
	}
}

func TestWireStrictness(t *testing.T) {
	for _, document := range []string{
		`{"task":"x","unknown":1}`,
		`{} {}`,
		`not json`,
	} {
		if _, err := decodeRequest(strings.NewReader(document)); err == nil {
			t.Fatalf("accepted %q", document)
		}
	}
	if _, err := decodeResponse(strings.NewReader(`{"ok":true,"extra":1}`)); err == nil {
		t.Fatal("unknown response field accepted")
	}
}

func TestHandlerErrorIsSanitized(t *testing.T) {
	socket := startTestServer(t, handlerFunc(func(context.Context, Request) (string, error) {
		return "", coded(codeUnavailable, errors.New("secret filesystem detail"))
	}))
	_, err := Call(context.Background(), socket, Request{
		Task:    strings.Repeat("a", 32),
		Backend: "media",
		Name:    "x",
		SHA256:  strings.Repeat("b", 64),
	})
	if err == nil || !strings.Contains(err.Error(), codeUnavailable) ||
		strings.Contains(err.Error(), "secret") {
		t.Fatalf("unexpected error: %v", err)
	}
}
