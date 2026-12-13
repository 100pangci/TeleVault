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

func (f handlerFunc) Status(context.Context) (*StatusReport, error) {
	return nil, coded(codeStatus, errors.New("status not implemented"))
}

func (f handlerFunc) GetPolicy(context.Context) (*PolicyView, error) {
	return nil, coded(codePolicy, errors.New("policy not implemented"))
}

func (f handlerFunc) PreviewPolicy(context.Context, Policy) (*PolicyPreview, error) {
	return nil, coded(codePolicy, errors.New("policy not implemented"))
}

func (f handlerFunc) ApplyPolicy(context.Context, Policy) (*PolicyPreview, error) {
	return nil, coded(codePolicy, errors.New("policy not implemented"))
}

type testHandler struct {
	handle    func(context.Context, Request) (string, error)
	status    func(context.Context) (*StatusReport, error)
	getPolicy func(context.Context) (*PolicyView, error)
	preview   func(context.Context, Policy) (*PolicyPreview, error)
	apply     func(context.Context, Policy) (*PolicyPreview, error)
}

func (h *testHandler) Handle(ctx context.Context, request Request) (string, error) {
	if h.handle == nil {
		return "", coded(codeInternal, errors.New("archive not implemented"))
	}
	return h.handle(ctx, request)
}

func (h *testHandler) Status(ctx context.Context) (*StatusReport, error) {
	if h.status == nil {
		return nil, coded(codeStatus, errors.New("status not implemented"))
	}
	return h.status(ctx)
}

func (h *testHandler) GetPolicy(ctx context.Context) (*PolicyView, error) {
	if h.getPolicy == nil {
		return nil, coded(codePolicy, errors.New("policy not implemented"))
	}
	return h.getPolicy(ctx)
}

func (h *testHandler) PreviewPolicy(ctx context.Context, candidate Policy) (*PolicyPreview, error) {
	if h.preview == nil {
		return nil, coded(codePolicy, errors.New("policy not implemented"))
	}
	return h.preview(ctx, candidate)
}

func (h *testHandler) ApplyPolicy(ctx context.Context, candidate Policy) (*PolicyPreview, error) {
	if h.apply == nil {
		return nil, coded(codePolicy, errors.New("policy not implemented"))
	}
	return h.apply(ctx, candidate)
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

func TestManagementRoundTrip(t *testing.T) {
	report := &StatusReport{
		Staging:  "/srv/staging",
		StateDir: "/srv/state",
		Backends: []BackendStatus{{
			ID:             "media",
			Kind:           KindLocal,
			MountPoint:     "/srv/destination",
			Subdirectory:   "Telegram",
			Destination:    DestinationStatus{Exists: true, Writable: true},
			ArchiveAllowed: true,
		}},
	}
	view := &PolicyView{
		Staging:      "/srv/staging",
		StateDir:     "/srv/state",
		VeraCryptBin: "/usr/bin/veracrypt",
		Backends: []PolicyBackend{{
			ID:           "media",
			Kind:         KindLocal,
			MountPoint:   "/srv/destination",
			Subdirectory: "Telegram",
		}},
		Allowed: []AllowedTarget{{Kind: KindLocal, MountPoint: "/srv/destination"}},
	}
	preview := &PolicyPreview{Valid: true, ArchiveReady: true, Status: report}
	applied := false
	socket := startTestServer(t, &testHandler{
		status: func(context.Context) (*StatusReport, error) {
			return report, nil
		},
		getPolicy: func(context.Context) (*PolicyView, error) {
			return view, nil
		},
		preview: func(_ context.Context, candidate Policy) (*PolicyPreview, error) {
			if len(candidate.Backends) != 1 || candidate.Backends[0].Subdirectory != "Other" {
				t.Errorf("unexpected candidate: %+v", candidate)
			}
			return preview, nil
		},
		apply: func(_ context.Context, candidate Policy) (*PolicyPreview, error) {
			applied = true
			if len(candidate.Backends) != 1 || candidate.Backends[0].ReserveBytes != 1234 {
				t.Errorf("unexpected applied candidate: %+v", candidate)
			}
			return preview, nil
		},
	})

	gotStatus, err := Status(context.Background(), socket)
	if err != nil || gotStatus.Staging != report.Staging || len(gotStatus.Backends) != 1 ||
		!gotStatus.Backends[0].ArchiveAllowed {
		t.Fatalf("status=%+v err=%v", gotStatus, err)
	}
	gotPolicy, err := GetPolicy(context.Background(), socket)
	if err != nil || gotPolicy.VeraCryptBin != view.VeraCryptBin ||
		len(gotPolicy.Allowed) != 1 || gotPolicy.Allowed[0].MountPoint != "/srv/destination" {
		t.Fatalf("policy=%+v err=%v", gotPolicy, err)
	}
	candidate := Policy{Backends: []PolicyBackend{{
		ID:           "media",
		Kind:         KindLocal,
		MountPoint:   "/srv/destination",
		Subdirectory: "Other",
	}}}
	gotPreview, err := PreviewPolicy(context.Background(), socket, candidate)
	if err != nil || !gotPreview.Valid || gotPreview.Status == nil {
		t.Fatalf("preview=%+v err=%v", gotPreview, err)
	}
	candidate.Backends[0].ReserveBytes = 1234
	gotApply, err := ApplyPolicy(context.Background(), socket, candidate)
	if err != nil || !gotApply.Valid || !applied {
		t.Fatalf("apply=%+v applied=%v err=%v", gotApply, applied, err)
	}
}

func TestManagementValidationAndSanitization(t *testing.T) {
	socket := startTestServer(t, &testHandler{
		preview: func(context.Context, Policy) (*PolicyPreview, error) {
			return &PolicyPreview{Valid: false, Error: "at least one backend is required"}, nil
		},
		apply: func(context.Context, Policy) (*PolicyPreview, error) {
			return nil, coded(codePolicy, errors.New("secret config path"))
		},
	})
	preview, err := PreviewPolicy(context.Background(), socket, Policy{})
	if err != nil || preview.Valid || !strings.Contains(preview.Error, "at least one backend") {
		t.Fatalf("invalid preview=%+v err=%v", preview, err)
	}
	_, err = ApplyPolicy(context.Background(), socket, Policy{})
	if err == nil || !strings.Contains(err.Error(), codePolicy) || strings.Contains(err.Error(), "secret") {
		t.Fatalf("unexpected apply error: %v", err)
	}

	for _, document := range []string{
		`{"op":"status","task":"x"}`,
		`{"op":"status","task":""}`,
		`{"op":"policy.preview"}`,
		`{"op":"policy.preview","policy":{"backends":[],"extra":1}}`,
		`{"op":"delete"}`,
	} {
		conn, err := net.Dial("unix", socket)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Write([]byte(document + "\n")); err != nil {
			conn.Close()
			t.Fatal(err)
		}
		response, err := decodeResponse(conn)
		conn.Close()
		if err != nil {
			t.Fatal(err)
		}
		if response.OK || response.Error != codeInvalid {
			t.Fatalf("%s: unexpected response: %+v", document, response)
		}
	}
}
