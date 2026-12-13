package storage

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"
)

const dialTimeout = 10 * time.Second

// Call sends one request to a storage agent over a Unix socket. It returns the
// durable receipt for an archive request, or a status string when Name is
// empty. The client only uses portable net and context APIs so it can be
// compiled on Windows; it is expected to run wherever the socket is reachable.
func Call(ctx context.Context, socket string, request Request) (string, error) {
	if ctx == nil {
		return "", errors.New("storage: nil context")
	}
	if socket == "" || strings.ContainsRune(socket, 0) {
		return "", errors.New("storage: invalid socket path")
	}
	if err := request.Validate(); err != nil {
		return "", fmt.Errorf("storage: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}

	dialer := net.Dialer{Timeout: dialTimeout}
	conn, err := dialer.DialContext(ctx, "unix", socket)
	if err != nil {
		return "", fmt.Errorf("storage: connect: %w", err)
	}
	defer conn.Close()

	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetWriteDeadline(deadline)
	} else {
		_ = conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
	}
	if err := encodeRequest(conn, request); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}
		return "", fmt.Errorf("storage: send request: %w", err)
	}

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetReadDeadline(deadline)
	} else {
		_ = conn.SetReadDeadline(time.Time{})
	}
	response, err := decodeResponse(conn)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}
		return "", fmt.Errorf("storage: read response: %w", err)
	}
	if !response.OK {
		if response.Error == "" {
			response.Error = "agent rejected request"
		}
		return "", fmt.Errorf("storage: %s", response.Error)
	}
	if response.Result == "" {
		return "", errors.New("storage: empty agent response")
	}
	return response.Result, nil
}
