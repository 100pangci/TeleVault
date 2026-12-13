package proxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
)

// TelegramEndpoint is the destination used by Check. A successful SOCKS5
// CONNECT to this address proves that the selected node can reach Telegram.
const TelegramEndpoint = "api.telegram.org:443"

var (
	// ErrCoreNotRunning reports that v2rayN has no running Core.
	ErrCoreNotRunning = errors.New("proxy: v2rayN Core is not running")

	// ErrNoProfile reports that no profile is selected.
	ErrNoProfile = errors.New("proxy: no profile selected")

	// ErrProfileMismatch reports that the Core is running a different profile
	// than the persisted selection. Telegram would use the old node.
	ErrProfileMismatch = errors.New("proxy: running profile differs from the selected profile")

	// ErrDirectRoute reports that the active routing profile can send Telegram
	// traffic to the direct outbound.
	ErrDirectRoute = errors.New("proxy: active routing rules can send Telegram traffic direct")

	// ErrAlternateRoute reports that the active routing profile can send
	// Telegram traffic through an outbound other than the selected node.
	ErrAlternateRoute = errors.New("proxy: active routing rules can send Telegram traffic to another outbound")

	// ErrRoutingAuditIncomplete reports that the active routing profile
	// contains rules the audit cannot prove safe, such as unknown GeoSite or
	// GeoIP categories, process rules, or a full Core config template.
	ErrRoutingAuditIncomplete = errors.New("proxy: routing audit is incomplete")

	// ErrSOCKSListenerMismatch reports that socksURL does not point at the local
	// listener port owned by the running v2rayN Core.
	ErrSOCKSListenerMismatch = errors.New("proxy: SOCKS URL does not match the running v2rayN listener")
)

// Check verifies that Telegram traffic will use the selected proxy node:
//
//  1. /api/health responds;
//  2. the Core is running the selected profile;
//  3. the active routing profile has no direct or alternate Telegram path and
//     every possible match can be evaluated;
//  4. socksURL points at the local listener port reported by v2rayN, when a
//     port is reported;
//  5. a SOCKS5 CONNECT to api.telegram.org:443 through socksURL succeeds.
//
// The caller must send Telegram clients through the same socksURL, for example
// with NewHTTPClient. Check returns a sentinel error for Core, profile, route,
// listener, or reachability failures. Unknown route categories and
// process-scoped rules fail closed with ErrRoutingAuditIncomplete; use
// AuditRouting to inspect them.
func (c *Client) Check(ctx context.Context, socksURL string) error {
	if err := c.Health(ctx); err != nil {
		return err
	}

	status, err := c.Status(ctx)
	if err != nil {
		return err
	}
	if !status.CoreRunning {
		return fmt.Errorf("%w (state %q)", ErrCoreNotRunning, status.RuntimeState)
	}
	if status.CurrentProfileID == "" {
		return ErrNoProfile
	}
	if status.RunningProfileID == "" || status.RunningProfileID != status.CurrentProfileID {
		return fmt.Errorf("%w: selected %q, running %q",
			ErrProfileMismatch, status.CurrentProfileID, status.RunningProfileID)
	}

	audit, err := c.AuditRouting(ctx)
	if err != nil {
		return err
	}
	if len(audit.Direct) > 0 {
		return fmt.Errorf("%w: %s", ErrDirectRoute, describeRisk(audit.Direct[0]))
	}
	if len(audit.Alternate) > 0 {
		return fmt.Errorf("%w: %s", ErrAlternateRoute, describeRisk(audit.Alternate[0]))
	}
	if len(audit.Warnings) > 0 {
		return fmt.Errorf("%w: %s", ErrRoutingAuditIncomplete, audit.Warnings[0])
	}

	dialer, err := NewDialer(socksURL)
	if err != nil {
		return err
	}
	if wantPort := listenerPort(status); wantPort > 0 {
		_, port, err := net.SplitHostPort(dialer.address)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrSOCKSListenerMismatch, err)
		}
		if port != strconv.Itoa(wantPort) {
			return fmt.Errorf("%w: SOCKS URL port %s, v2rayN listener port %d",
				ErrSOCKSListenerMismatch, port, wantPort)
		}
	}
	if err := dialer.Probe(ctx, TelegramEndpoint); err != nil {
		return fmt.Errorf("proxy: Telegram probe through %s failed: %w", socksURL, err)
	}
	return nil
}

// listenerPort returns the local proxy port reported by the WebAPI, preferring
// the configured port. Zero means the WebAPI did not report a port.
func listenerPort(status Status) int {
	if status.ConfiguredProxyPort > 0 {
		return status.ConfiguredProxyPort
	}
	return status.RunningProxyPort
}

func describeRisk(risk RoutingRisk) string {
	name := risk.Remarks
	if name == "" {
		name = risk.RuleID
	}
	if name == "" {
		name = "final outbound"
	}
	return fmt.Sprintf("%s: %s", name, risk.Reason)
}
