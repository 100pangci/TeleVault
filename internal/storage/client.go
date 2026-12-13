package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

const dialTimeout = 10 * time.Second

// Call sends one archive or legacy status request to a storage agent over a
// Unix socket. It returns the durable receipt for an archive request, or a
// status string when Name is empty. The client only uses portable net and
// context APIs so it can be compiled on Windows.
func Call(ctx context.Context, socket string, request Request) (string, error) {
	if err := validateClient(ctx, socket); err != nil {
		return "", err
	}
	if err := request.Validate(); err != nil {
		return "", fmt.Errorf("storage: %w", err)
	}
	response, err := roundTrip(ctx, socket, func(w io.Writer) error {
		return encodeRequest(w, request)
	})
	if err != nil {
		return "", err
	}
	if response.Result == "" {
		return "", errors.New("storage: empty agent response")
	}
	return response.Result, nil
}

// Status returns a live, read-only view of every configured backend. The
// response includes the configured paths, volume names matching each pattern,
// mount verification, free space and whether archiving is currently allowed.
func Status(ctx context.Context, socket string) (*StatusReport, error) {
	response, err := managementCall(ctx, socket, opStatus)
	if err != nil {
		return nil, err
	}
	if response.Status == nil {
		return nil, errors.New("storage: malformed status response")
	}
	return response.Status, nil
}

// GetPolicy returns the current editable backend policy and the destination
// combinations that the host configuration authorized at agent startup.
func GetPolicy(ctx context.Context, socket string) (*PolicyView, error) {
	response, err := managementCall(ctx, socket, opPolicyGet)
	if err != nil {
		return nil, err
	}
	if response.Policy == nil {
		return nil, errors.New("storage: malformed policy response")
	}
	return response.Policy, nil
}

// PreviewPolicy validates a candidate policy and returns the live result of
// what the candidate would recognize. Nothing is changed.
func PreviewPolicy(ctx context.Context, socket string, candidate Policy) (*PolicyPreview, error) {
	return policyCall(ctx, socket, opPolicyPreview, candidate)
}

// ApplyPolicy validates and live-inspects a candidate, atomically replaces the
// host policy file and activates it in the running agent. Invalid candidates
// return a preview with Valid=false and are not written.
func ApplyPolicy(ctx context.Context, socket string, candidate Policy) (*PolicyPreview, error) {
	return policyCall(ctx, socket, opPolicyApply, candidate)
}

func policyCall(ctx context.Context, socket, op string, candidate Policy) (*PolicyPreview, error) {
	if err := validateClient(ctx, socket); err != nil {
		return nil, err
	}
	response, err := roundTrip(ctx, socket, func(w io.Writer) error {
		return encodePolicyRequest(w, op, candidate)
	})
	if err != nil {
		return nil, err
	}
	if response.Preview == nil {
		return nil, errors.New("storage: malformed policy response")
	}
	return response.Preview, nil
}

func managementCall(ctx context.Context, socket, op string) (wireResponse, error) {
	if err := validateClient(ctx, socket); err != nil {
		return wireResponse{}, err
	}
	return roundTrip(ctx, socket, func(w io.Writer) error {
		return encodeOpRequest(w, op)
	})
}

func validateClient(ctx context.Context, socket string) error {
	if ctx == nil {
		return errors.New("storage: nil context")
	}
	if socket == "" || strings.ContainsRune(socket, 0) {
		return errors.New("storage: invalid socket path")
	}
	return ctx.Err()
}

func roundTrip(ctx context.Context, socket string, encode func(io.Writer) error) (wireResponse, error) {
	dialer := net.Dialer{Timeout: dialTimeout}
	conn, err := dialer.DialContext(ctx, "unix", socket)
	if err != nil {
		return wireResponse{}, fmt.Errorf("storage: connect: %w", err)
	}
	defer conn.Close()

	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetWriteDeadline(deadline)
	} else {
		_ = conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
	}
	if err := encode(conn); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return wireResponse{}, ctxErr
		}
		return wireResponse{}, fmt.Errorf("storage: send request: %w", err)
	}

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetReadDeadline(deadline)
	} else {
		_ = conn.SetReadDeadline(time.Time{})
	}
	response, err := decodeResponse(conn)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return wireResponse{}, ctxErr
		}
		return wireResponse{}, fmt.Errorf("storage: read response: %w", err)
	}
	if !response.OK {
		if response.Error == "" {
			response.Error = "agent rejected request"
		}
		return response, fmt.Errorf("storage: %s", response.Error)
	}
	return response, nil
}
