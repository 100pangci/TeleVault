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
	codeStatus      = "status failed"
	codePolicy      = "policy failed"
)

func coded(code string, err error) error {
	return &codedError{code: code, err: err}
}

// handler is implemented by the Linux agent. A fake handler is used by the
// protocol tests, which keeps the wire contract testable on any platform.
type handler interface {
	Handle(context.Context, Request) (string, error)
	Status(context.Context) (*StatusReport, error)
	GetPolicy(context.Context) (*PolicyView, error)
	PreviewPolicy(context.Context, Policy) (*PolicyPreview, error)
	ApplyPolicy(context.Context, Policy) (*PolicyPreview, error)
}

type codedError struct {
	code string
	err  error
}

func (e *codedError) Error() string { return e.code }
func (e *codedError) Unwrap() error { return e.err }

func errorCode(err error, fallback string) string {
	var coded *codedError
	if errors.As(err, &coded) {
		return coded.code
	}
	return fallback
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
		rejectInvalid(conn)
		return
	}

	var response wireResponse
	switch request.Op {
	case "":
		if request.Policy != nil {
			rejectInvalid(conn)
			return
		}
		archiveRequest := request.archiveRequest()
		if err := archiveRequest.Validate(); err != nil {
			rejectInvalid(conn)
			return
		}
		result, err := h.Handle(ctx, archiveRequest)
		response = wireResponse{OK: true, Result: result}
		if err != nil {
			response = failureResponse(ctx, request, err, codeInternal)
		}
	case opStatus:
		if !request.managementOnly() || request.Policy != nil {
			rejectInvalid(conn)
			return
		}
		status, err := h.Status(ctx)
		response = wireResponse{OK: true, Status: status}
		if err != nil {
			response = failureResponse(ctx, request, err, codeStatus)
		}
	case opPolicyGet:
		if !request.managementOnly() || request.Policy != nil {
			rejectInvalid(conn)
			return
		}
		policy, err := h.GetPolicy(ctx)
		response = wireResponse{OK: true, Policy: policy}
		if err != nil {
			response = failureResponse(ctx, request, err, codePolicy)
		}
	case opPolicyPreview, opPolicyApply:
		if !request.managementOnly() || request.Policy == nil {
			rejectInvalid(conn)
			return
		}
		var preview *PolicyPreview
		if request.Op == opPolicyPreview {
			preview, err = h.PreviewPolicy(ctx, *request.Policy)
		} else {
			preview, err = h.ApplyPolicy(ctx, *request.Policy)
		}
		response = wireResponse{OK: true, Preview: preview}
		if err != nil {
			response = failureResponse(ctx, request, err, codePolicy)
		}
	default:
		rejectInvalid(conn)
		return
	}

	_ = conn.SetWriteDeadline(time.Now().Add(responseWriteTimeout))
	if err := encodeResponse(conn, response); err != nil && !errors.Is(err, io.ErrClosedPipe) {
		slog.Debug("storage agent response failed", "error", err)
	}
}

func rejectInvalid(conn net.Conn) {
	_ = conn.SetWriteDeadline(time.Now().Add(responseWriteTimeout))
	_ = encodeResponse(conn, wireResponse{Error: codeInvalid})
}

func failureResponse(ctx context.Context, request wireRequest, err error, fallback string) wireResponse {
	if ctx.Err() != nil {
		return wireResponse{Error: "agent stopping"}
	}
	slog.Warn("storage agent request failed",
		"op", request.Op,
		"task", request.Task,
		"backend", request.Backend,
		"error", err)
	return wireResponse{Error: errorCode(err, fallback)}
}
