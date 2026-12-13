package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// Listener is one Core inbound from GET /api/status.
type Listener struct {
	Name          string   `json:"name"`
	Protocols     []string `json:"protocols"`
	ListenAddress string   `json:"listenAddress"`
	Port          int      `json:"port"`
	Listening     bool     `json:"listening"`
}

// Status is the subset of GET /api/status used by TeleVault. The WebAPI
// reports both the persisted selection (Current*) and the profile the Core is
// actually running (Running*). They can differ after a failed switch.
type Status struct {
	CoreRunning         bool       `json:"coreRunning"`
	CoreType            string     `json:"coreType"`
	RuntimeState        string     `json:"runtimeState"`
	RuntimeFailure      string     `json:"runtimeFailure"`
	CurrentProfileID    string     `json:"currentProfileId"`
	CurrentProfileName  string     `json:"currentProfileName"`
	RunningProfileID    string     `json:"runningProfileId"`
	RunningProfileName  string     `json:"runningProfileName"`
	ConfiguredProxyPort int        `json:"configuredProxyPort"`
	RunningProxyPort    int        `json:"runningProxyPort"`
	WebVersion          string     `json:"webVersion"`
	GitCommit           string     `json:"gitCommit"`
	RuntimeIdentifier   string     `json:"runtimeIdentifier"`
	WebBuildDate        string     `json:"webBuildDate"`
	Listeners           []Listener `json:"listeners"`
}

// Status returns the WebAPI status document. It requires a valid Management
// Key. Unlike Current, it also reports whether the Core is running, which
// profile the Core actually started, and the WebAPI build identity.
func (c *Client) Status(ctx context.Context) (Status, error) {
	data, err := c.doJSON(ctx, http.MethodGet, "/api/status", nil, nil, true)
	if err != nil {
		return Status{}, err
	}

	var status Status
	if err := json.Unmarshal(data, &status); err != nil {
		return Status{}, fmt.Errorf("proxy: invalid /api/status response: %w", err)
	}
	return status, nil
}

// Version returns the v2rayN.WebAPI version. GET /api/status always reports it;
// the X-v2rayn-WebAPI-version header from /api/health is used as a fallback for
// loopback deployments where the status document is unavailable.
func (c *Client) Version(ctx context.Context) (string, error) {
	status, err := c.Status(ctx)
	if err != nil {
		return "", err
	}
	if version := strings.TrimSpace(status.WebVersion); version != "" {
		return version, nil
	}

	version, err := c.health(ctx)
	if err != nil {
		return "", err
	}
	if version != "" {
		return version, nil
	}
	return "", errors.New("proxy: v2rayN did not report a WebAPI version")
}

// Current returns the selected profile indexId from GET /api/status. The value
// is the persisted selection and may differ from the profile that is actually
// running; use Status or Check for liveness. An unselected instance returns an
// empty string and a nil error.
func (c *Client) Current(ctx context.Context) (string, error) {
	status, err := c.Status(ctx)
	if err != nil {
		return "", err
	}
	return status.CurrentProfileID, nil
}

// health validates the public health endpoint and returns the optional WebAPI
// version header. The header is only emitted for loopback diagnostic requests.
func (c *Client) health(ctx context.Context) (string, error) {
	resp, body, err := c.roundTrip(ctx, http.MethodGet, "/api/health", nil, nil, "")
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", &Error{
			Method:     http.MethodGet,
			Path:       "/api/health",
			StatusCode: resp.StatusCode,
			Message:    trimBody(body),
		}
	}

	var health struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(body, &health); err != nil {
		return "", fmt.Errorf("proxy: invalid /api/health response: %w", err)
	}
	if health.Status != "ok" {
		return "", fmt.Errorf("proxy: v2rayN health status is %q", health.Status)
	}
	return strings.TrimSpace(resp.Header.Get("X-v2rayn-WebAPI-version")), nil
}
