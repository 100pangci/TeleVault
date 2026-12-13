package proxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	socks5Version       = 5
	socks5NoAuth        = 0
	socks5UserPass      = 2
	socks5Connect       = 1
	socks5IPv4          = 1
	socks5DomainName    = 3
	socks5IPv6          = 4
	socks5NoAcceptable  = 0xff
	socks5AuthVersion   = 1
	socks5AuthSucceeded = 0
)

// Dialer dials TCP connections through a SOCKS5 listener such as v2rayN's
// mixed inbound. It never falls back to a direct connection.
type Dialer struct {
	address  string
	username string
	password string
	timeout  time.Duration
}

// NewDialer parses a socks5:// or socks5h:// URL with an explicit host and
// port. Optional userinfo is used for SOCKS5 username/password
// authentication. Both schemes send the destination host name to the proxy, so
// DNS resolution happens on the v2rayN side.
func NewDialer(rawURL string) (*Dialer, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil, errors.New("proxy: SOCKS5 URL is empty")
	}

	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, errors.New("proxy: invalid SOCKS5 URL")
	}
	switch strings.ToLower(u.Scheme) {
	case "socks5", "socks5h":
	default:
		return nil, fmt.Errorf("proxy: SOCKS5 URL has unsupported scheme %q", u.Scheme)
	}
	if u.Host == "" {
		return nil, errors.New("proxy: SOCKS5 URL has no host")
	}
	if u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("proxy: SOCKS5 URL must not contain a path, query, or fragment")
	}

	host, port, err := net.SplitHostPort(u.Host)
	if err != nil {
		return nil, fmt.Errorf("proxy: SOCKS5 URL requires an explicit host and port: %w", err)
	}
	if host == "" {
		return nil, errors.New("proxy: SOCKS5 URL has no host")
	}
	portNumber, err := strconv.Atoi(port)
	if err != nil || portNumber < 1 || portNumber > 65535 {
		return nil, errors.New("proxy: SOCKS5 URL has an invalid port")
	}

	d := &Dialer{
		address: net.JoinHostPort(host, port),
		timeout: 10 * time.Second,
	}
	if u.User != nil {
		d.username = u.User.Username()
		d.password, _ = u.User.Password()
		if d.username == "" {
			return nil, errors.New("proxy: SOCKS5 username is empty")
		}
		if len(d.username) > 255 || len(d.password) > 255 {
			return nil, errors.New("proxy: SOCKS5 username and password must be at most 255 bytes")
		}
	}
	return d, nil
}

// DialContext implements the net.Dialer contract and can be used directly as
// http.Transport.DialContext. Only TCP is supported.
func (d *Dialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	switch network {
	case "tcp", "tcp4", "tcp6":
	default:
		return nil, fmt.Errorf("proxy: SOCKS5 dial: unsupported network %q", network)
	}

	dialer := net.Dialer{Timeout: d.timeout}
	conn, err := dialer.DialContext(ctx, "tcp", d.address)
	if err != nil {
		return nil, fmt.Errorf("proxy: dial SOCKS5 %s: %w", d.address, err)
	}

	// Abort a handshake that is blocked on a read when the caller cancels.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	deadline := time.Now().Add(d.timeout)
	if contextDeadline, ok := ctx.Deadline(); ok && contextDeadline.Before(deadline) {
		deadline = contextDeadline
	}
	if err := conn.SetDeadline(deadline); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("proxy: set SOCKS5 deadline: %w", err)
	}

	if err := d.handshake(conn, address); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("proxy: clear SOCKS5 deadline: %w", err)
	}
	return conn, nil
}

// Probe verifies that address is reachable through the SOCKS5 listener. It
// performs a SOCKS5 CONNECT and closes the connection; the proxy only reports
// success after it has connected to the destination.
func (d *Dialer) Probe(ctx context.Context, address string) error {
	conn, err := d.DialContext(ctx, "tcp", address)
	if err != nil {
		return err
	}
	if err := conn.Close(); err != nil {
		return fmt.Errorf("proxy: close SOCKS5 probe: %w", err)
	}
	return nil
}

// NewHTTPClient returns an HTTP client whose transport dials every connection
// through the SOCKS5 listener at socksURL. No Proxy function is configured, so
// a failed proxy cannot silently turn into a direct connection.
func NewHTTPClient(socksURL string, timeout time.Duration) (*http.Client, error) {
	dialer, err := NewDialer(socksURL)
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
	}
	return &http.Client{Transport: transport, Timeout: timeout}, nil
}

func (d *Dialer) handshake(conn net.Conn, address string) error {
	methods := []byte{socks5NoAuth}
	if d.username != "" {
		methods = append(methods, socks5UserPass)
	}

	greeting := append([]byte{socks5Version, byte(len(methods))}, methods...)
	if _, err := conn.Write(greeting); err != nil {
		return fmt.Errorf("proxy: SOCKS5 greeting: %w", err)
	}

	reply := make([]byte, 2)
	if _, err := io.ReadFull(conn, reply); err != nil {
		return fmt.Errorf("proxy: SOCKS5 greeting response: %w", err)
	}
	if reply[0] != socks5Version {
		return fmt.Errorf("proxy: SOCKS5 server returned version %d", reply[0])
	}
	switch reply[1] {
	case socks5NoAuth:
	case socks5UserPass:
		if d.username == "" {
			return errors.New("proxy: SOCKS5 server requires username/password authentication")
		}
		if err := d.authenticate(conn); err != nil {
			return err
		}
	case socks5NoAcceptable:
		return errors.New("proxy: SOCKS5 server rejected all authentication methods")
	default:
		return fmt.Errorf("proxy: SOCKS5 server selected unsupported authentication method %d", reply[1])
	}

	request, err := socks5ConnectRequest(address)
	if err != nil {
		return err
	}
	if _, err := conn.Write(request); err != nil {
		return fmt.Errorf("proxy: SOCKS5 CONNECT request: %w", err)
	}

	header := make([]byte, 4)
	if _, err := io.ReadFull(conn, header); err != nil {
		return fmt.Errorf("proxy: SOCKS5 CONNECT response: %w", err)
	}
	if header[0] != socks5Version {
		return fmt.Errorf("proxy: SOCKS5 server returned version %d", header[0])
	}
	if header[1] != 0 {
		return fmt.Errorf("proxy: SOCKS5 CONNECT %s failed: %s", address, socks5ReplyText(header[1]))
	}

	addressLength := 0
	switch header[3] {
	case socks5IPv4:
		addressLength = net.IPv4len
	case socks5IPv6:
		addressLength = net.IPv6len
	case socks5DomainName:
		length := make([]byte, 1)
		if _, err := io.ReadFull(conn, length); err != nil {
			return fmt.Errorf("proxy: SOCKS5 CONNECT address: %w", err)
		}
		addressLength = int(length[0])
	default:
		return fmt.Errorf("proxy: SOCKS5 CONNECT response has unsupported address type %d", header[3])
	}
	discard := make([]byte, addressLength+2) // address and port
	if _, err := io.ReadFull(conn, discard); err != nil {
		return fmt.Errorf("proxy: SOCKS5 CONNECT address: %w", err)
	}
	return nil
}

func (d *Dialer) authenticate(conn net.Conn) error {
	request := []byte{socks5AuthVersion, byte(len(d.username))}
	request = append(request, d.username...)
	request = append(request, byte(len(d.password)))
	request = append(request, d.password...)
	if _, err := conn.Write(request); err != nil {
		return fmt.Errorf("proxy: SOCKS5 authentication: %w", err)
	}

	reply := make([]byte, 2)
	if _, err := io.ReadFull(conn, reply); err != nil {
		return fmt.Errorf("proxy: SOCKS5 authentication response: %w", err)
	}
	if reply[0] != socks5AuthVersion || reply[1] != socks5AuthSucceeded {
		return errors.New("proxy: SOCKS5 username/password authentication failed")
	}
	return nil
}

func socks5ConnectRequest(address string) ([]byte, error) {
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("proxy: invalid SOCKS5 target %q: %w", address, err)
	}
	if host == "" {
		return nil, fmt.Errorf("proxy: invalid SOCKS5 target %q: empty host", address)
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return nil, fmt.Errorf("proxy: invalid SOCKS5 target port %q", portText)
	}

	request := []byte{socks5Version, socks5Connect, 0}
	if ip := net.ParseIP(host); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			request = append(request, socks5IPv4)
			request = append(request, ip4...)
		} else {
			request = append(request, socks5IPv6)
			request = append(request, ip.To16()...)
		}
	} else {
		if len(host) > 255 {
			return nil, fmt.Errorf("proxy: SOCKS5 target host name is too long")
		}
		request = append(request, socks5DomainName, byte(len(host)))
		request = append(request, host...)
	}
	return append(request, byte(port>>8), byte(port)), nil
}

func socks5ReplyText(code byte) string {
	switch code {
	case 1:
		return "general SOCKS server failure"
	case 2:
		return "connection not allowed by ruleset"
	case 3:
		return "network unreachable"
	case 4:
		return "host unreachable"
	case 5:
		return "connection refused"
	case 6:
		return "TTL expired"
	case 7:
		return "command not supported"
	case 8:
		return "address type not supported"
	default:
		return "unknown SOCKS5 error " + strconv.Itoa(int(code))
	}
}
