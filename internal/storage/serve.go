package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"time"
)

const (
	maxConcurrentConnections = 16
	requestReadTimeout       = 30 * time.Second
	responseWriteTimeout     = 60 * time.Second

	codeInvalid     = "invalid request"
	codeUnknown     = "unknown backend"
	codeUnavailable = "backend unavailable"
	codeSource      = "staged file rejected"
	codeConflict    = "archive conflict"
	codeInternal    = "archive failed"
)

func coded(code string, err error) error {
	return &codedError{code: code, err: err}
}

// handler is implemented by the Linux agent. A fake handler is used by the
// protocol tests, which keeps the wire contract testable on any platform.
type handler interface {
	Handle(context.Context, Request) (string, error)
}

type codedError struct {
	code string
	err  error
}

func (e *codedError) Error() string { return e.code }
func (e *codedError) Unwrap() error { return e.err }

func errorCode(err error) string {
	var coded *codedError
	if errors.As(err, &coded) {
		return coded.code
	}
	return "archive failed"
}

func serve(ctx context.Context, listener net.Listener, h handler) error {
	if listener == nil || h == nil {
		return errors.New("storage: invalid server")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	var wait sync.WaitGroup
	defer wait.Wait()
	defer listener.Close()

	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()

	slots := make(chan struct{}, maxConcurrentConnections)
	for {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			return nil
		}
		conn, err := listener.Accept()
		if err != nil {
			<-slots
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			if temporary, ok := err.(interface{ Temporary() bool }); ok && temporary.Temporary() {
				time.Sleep(50 * time.Millisecond)
				continue
			}
			return fmt.Errorf("storage: accept: %w", err)
		}
		wait.Add(1)
		go func() {
			defer wait.Done()
			defer func() { <-slots }()
			defer conn.Close()
			serveConn(ctx, conn, h)
		}()
	}
}

func serveConn(ctx context.Context, conn net.Conn, h handler) {
	if err := authorizePeer(conn); err != nil {
		slog.Warn("storage agent rejected peer", "error", err)
		return
	}
	_ = conn.SetReadDeadline(time.Now().Add(requestReadTimeout))
	request, err := decodeRequest(conn)
	_ = conn.SetReadDeadline(time.Time{})
	if err != nil {
		_ = conn.SetWriteDeadline(time.Now().Add(responseWriteTimeout))
		_ = encodeResponse(conn, wireResponse{Error: "invalid request"})
		return
	}
	if err := request.Validate(); err != nil {
		_ = conn.SetWriteDeadline(time.Now().Add(responseWriteTimeout))
		_ = encodeResponse(conn, wireResponse{Error: "invalid request"})
		return
	}

	result, err := h.Handle(ctx, request)
	response := wireResponse{OK: true, Result: result}
	if err != nil {
		if ctx.Err() != nil {
			response = wireResponse{Error: "agent stopping"}
		} else {
			slog.Warn("storage agent request failed", "request", describeRequest(request), "error", err)
			response = wireResponse{Error: errorCode(err)}
		}
	}
	_ = conn.SetWriteDeadline(time.Now().Add(responseWriteTimeout))
	if err := encodeResponse(conn, response); err != nil && !errors.Is(err, io.ErrClosedPipe) {
		slog.Debug("storage agent response failed", "error", err)
	}
}
