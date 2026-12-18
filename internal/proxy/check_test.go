package proxy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeSOCKS struct {
	t        *testing.T
	listener net.Listener

	mu          sync.Mutex
	targets     []string
	reject      bool
	response    []byte
	requireAuth bool
	authUser    string
	authSecret  string
}

func newFakeSOCKS(t *testing.T) *fakeSOCKS {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake SOCKS: %v", err)
	}
	f := &fakeSOCKS{t: t, listener: listener}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go f.handle(conn)
		}
	}()
	t.Cleanup(func() { _ = listener.Close() })
	return f
}

func (f *fakeSOCKS) URL() string {
	return "socks5://" + f.listener.Addr().String()
}

func (f *fakeSOCKS) Targets() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.targets...)
}

func (f *fakeSOCKS) handle(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	greeting := make([]byte, 2)
	if _, err := io.ReadFull(conn, greeting); err != nil {
		return
	}
	if greeting[0] != socks5Version {
		return
	}
	methods := make([]byte, int(greeting[1]))
	if _, err := io.ReadFull(conn, methods); err != nil {
		return
	}

	f.mu.Lock()
	requireAuth := f.requireAuth
	authUser := f.authUser
	authSecret := f.authSecret
	f.mu.Unlock()

	method := byte(socks5NoAuth)
	if requireAuth {
		if !bytes.Contains(methods, []byte{socks5UserPass}) {
			_, _ = conn.Write([]byte{socks5Version, socks5NoAcceptable})
			return
		}
		method = socks5UserPass
	}
	if _, err := conn.Write([]byte{socks5Version, method}); err != nil {
		return
	}

	if method == socks5UserPass {
		header := make([]byte, 2)
		if _, err := io.ReadFull(conn, header); err != nil {
			return
		}
		user := make([]byte, int(header[1]))
		if _, err := io.ReadFull(conn, user); err != nil {
			return
		}
		length := make([]byte, 1)
		if _, err := io.ReadFull(conn, length); err != nil {
			return
		}
		secret := make([]byte, int(length[0]))
		if _, err := io.ReadFull(conn, secret); err != nil {
			return
		}
		if string(user) != authUser || string(secret) != authSecret {
			_, _ = conn.Write([]byte{socks5AuthVersion, 1})
			return
		}
		_, _ = conn.Write([]byte{socks5AuthVersion, socks5AuthSucceeded})
	}

	request := make([]byte, 4)
	if _, err := io.ReadFull(conn, request); err != nil {
		return
	}
	if request[0] != socks5Version || request[1] != socks5Connect {
		return
	}

	var host string
	switch request[3] {
	case socks5IPv4:
		address := make([]byte, net.IPv4len)
		if _, err := io.ReadFull(conn, address); err != nil {
			return
		}
		host = net.IP(address).String()
	case socks5IPv6:
		address := make([]byte, net.IPv6len)
		if _, err := io.ReadFull(conn, address); err != nil {
			return
		}
		host = net.IP(address).String()
	case socks5DomainName:
		length := make([]byte, 1)
		if _, err := io.ReadFull(conn, length); err != nil {
			return
		}
		name := make([]byte, int(length[0]))
		if _, err := io.ReadFull(conn, name); err != nil {
			return
		}
		host = string(name)
	default:
		return
	}
	portBytes := make([]byte, 2)
	if _, err := io.ReadFull(conn, portBytes); err != nil {
		return
	}
	port := int(binary.BigEndian.Uint16(portBytes))

	f.mu.Lock()
	f.targets = append(f.targets, net.JoinHostPort(host, strconv.Itoa(port)))
	reject := f.reject
	response := append([]byte(nil), f.response...)
	f.mu.Unlock()

	if reject {
		_, _ = conn.Write([]byte{socks5Version, 5, 0, socks5IPv4, 0, 0, 0, 0, 0, 0})
		return
	}
	if _, err := conn.Write([]byte{socks5Version, 0, 0, socks5IPv4, 0, 0, 0, 0, 0, 0}); err != nil {
		return
	}
	if response == nil {
		return
	}

	reader := bufio.NewReader(conn)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		if line == "\r\n" {
			break
		}
	}
	_, _ = conn.Write(response)
}

func TestStatusReportsCoreSelectionAndVersion(t *testing.T) {
	f := newFakeServer(t)
	client := newTestClient(t, f)

	f.mu.Lock()
	f.coreRunning = true
	f.coreType = "xray"
	f.currentProfileID = "node-a"
	f.currentProfileName = "Node A"
	f.runningProfileID = "node-a"
	f.runningProfileName = "Node A"
	f.webVersion = "8.0.6"
	f.listeners = []Listener{{
		Name: "local", Protocols: []string{"mixed"}, ListenAddress: "0.0.0.0", Port: 10808, Listening: true,
	}}
	f.mu.Unlock()

	status, err := client.Status(context.Background())
	if err != nil {
		t.Fatalf("Status() error = %v", err)
	}
	if !status.CoreRunning || status.CurrentProfileID != "node-a" || status.RunningProfileID != "node-a" {
		t.Fatalf("Status() = %#v", status)
	}
	if len(status.Listeners) != 1 || !status.Listeners[0].Listening || status.Listeners[0].Port != 10808 {
		t.Fatalf("Status().Listeners = %#v", status.Listeners)
	}

	version, err := client.Version(context.Background())
	if err != nil {
		t.Fatalf("Version() error = %v", err)
	}
	if version != "8.0.6" {
		t.Fatalf("Version() = %q, want 8.0.6", version)
	}
}

func TestVersionFallsBackToHealthHeader(t *testing.T) {
	f := newFakeServer(t)
	client := newTestClient(t, f)

	f.mu.Lock()
	f.webVersion = ""
	f.healthVersion = "8.0.6-loopback"
	f.mu.Unlock()

	version, err := client.Version(context.Background())
	if err != nil {
		t.Fatalf("Version() error = %v", err)
	}
	if version != "8.0.6-loopback" {
		t.Fatalf("Version() = %q, want the health header value", version)
	}
}

func TestAuditRoutingSafeProfile(t *testing.T) {
	f := newFakeServer(t)
	client := newTestClient(t, f)

	f.mu.Lock()
	f.routingProfiles = []routingProfileView{{
		ID: "safe", Remarks: "V4-whitelist", IsActive: true, FinalOutboundTag: "proxy",
	}}
	f.routingRules["safe"] = []RoutingRule{
		{ID: "private-ip", Remarks: "private IP", OutboundTag: "direct", Enabled: true, IP: []string{"geoip:private"}},
		{ID: "cn-domain", Remarks: "CN domains", OutboundTag: "direct", Enabled: true, Domain: []string{"geosite:cn"}},
		{ID: "cn-ip", Remarks: "CN IPs", OutboundTag: "direct", Enabled: true, IP: []string{"geoip:cn"}},
		{ID: "dns-ip", Remarks: "public DNS", OutboundTag: "direct", Enabled: true, IP: []string{"223.5.5.5", "2001:4860:4860::8888"}},
		{ID: "ads", Remarks: "ads", OutboundTag: "direct", Enabled: true, Domain: []string{"geosite:category-ads-all"}},
		{ID: "disabled", Remarks: "disabled direct", OutboundTag: "direct", Enabled: false, Domain: []string{"geosite:telegram"}},
		{ID: "dns-rule", Remarks: "DNS rule", OutboundTag: "direct", Enabled: true, RuleType: "dns", Domain: []string{"geosite:telegram"}},
		{ID: "bittorrent", Remarks: "bittorrent", OutboundTag: "direct", Enabled: true, Protocol: []string{"bittorrent"}},
		{ID: "tun", Remarks: "tun only", OutboundTag: "direct", Enabled: true, InboundTag: []string{"tun"}},
		{ID: "proxy-all", Remarks: "proxy all", OutboundTag: "proxy", Enabled: true, Port: "0-65535"},
	}
	f.mu.Unlock()

	audit, err := client.AuditRouting(context.Background())
	if err != nil {
		t.Fatalf("AuditRouting() error = %v", err)
	}
	if audit.Unsafe() {
		t.Fatalf("AuditRouting() found risks: direct=%#v alternate=%#v", audit.Direct, audit.Alternate)
	}
	if len(audit.Warnings) != 0 {
		t.Fatalf("AuditRouting() warnings = %v, want none", audit.Warnings)
	}
	if audit.ProfileID != "safe" || audit.FinalOutbound != "proxy" {
		t.Fatalf("AuditRouting() profile = %#v", audit)
	}
}

func TestAuditRoutingFindsDirectPaths(t *testing.T) {
	tests := []struct {
		name string
		rule RoutingRule
	}{
		{name: "catch-all", rule: RoutingRule{OutboundTag: "direct", Enabled: true, Port: "0-65535", Network: "tcp"}},
		{name: "tls catch-all", rule: RoutingRule{OutboundTag: "direct", Enabled: true, Protocol: []string{"tls"}}},
		{name: "process-scoped", rule: RoutingRule{OutboundTag: "direct", Enabled: true, Process: []string{"tdl"}}},
		{name: "telegram geosite", rule: RoutingRule{OutboundTag: "direct", Enabled: true, Domain: []string{"geosite:telegram"}}},
		{name: "not-cn geosite", rule: RoutingRule{OutboundTag: "direct", Enabled: true, Domain: []string{"geosite:geolocation-!cn"}}},
		{name: "telegram suffix", rule: RoutingRule{OutboundTag: "direct", Enabled: true, Domain: []string{"domain:t.me"}}},
		{name: "telegram full", rule: RoutingRule{OutboundTag: "direct", Enabled: true, Domain: []string{"full:api.telegram.org"}}},
		{name: "telegram keyword", rule: RoutingRule{OutboundTag: "direct", Enabled: true, Domain: []string{"keyword:telegram"}}},
		{name: "telegram regexp", rule: RoutingRule{OutboundTag: "direct", Enabled: true, Domain: []string{"regexp:^api\\.telegram\\.org$"}}},
		{name: "telegram cidr", rule: RoutingRule{OutboundTag: "direct", Enabled: true, IP: []string{"149.154.160.0/20"}}},
		{name: "telegram ip", rule: RoutingRule{OutboundTag: "direct", Enabled: true, IP: []string{"149.154.167.50"}}},
		{name: "telegram geoip", rule: RoutingRule{OutboundTag: "direct", Enabled: true, IP: []string{"geoip:telegram"}}},
		{name: "telegram port", rule: RoutingRule{OutboundTag: "direct", Enabled: true, Port: "443", Domain: []string{"domain:telegram.org"}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newFakeServer(t)
			client := newTestClient(t, f)
			f.mu.Lock()
			f.routingProfiles = []routingProfileView{{ID: "active", Remarks: "active", IsActive: true}}
			f.routingRules["active"] = []RoutingRule{test.rule}
			f.mu.Unlock()

			audit, err := client.AuditRouting(context.Background())
			if err != nil {
				t.Fatalf("AuditRouting() error = %v", err)
			}
			if len(audit.Direct) != 1 {
				t.Fatalf("AuditRouting() direct = %#v, want one risk", audit.Direct)
			}
		})
	}
}

func TestAuditRoutingDirectFinalOutbound(t *testing.T) {
	f := newFakeServer(t)
	client := newTestClient(t, f)

	f.mu.Lock()
	f.routingProfiles = []routingProfileView{{
		ID: "black", Remarks: "blacklist", IsActive: true, FinalOutboundTag: "direct",
	}}
	f.mu.Unlock()

	audit, err := client.AuditRouting(context.Background())
	if err != nil {
		t.Fatalf("AuditRouting() error = %v", err)
	}
	if len(audit.Direct) != 1 || audit.Direct[0].OutboundTag != "direct" {
		t.Fatalf("AuditRouting() direct = %#v, want final direct", audit.Direct)
	}
}

func TestAuditRoutingFindsAlternateOutbound(t *testing.T) {
	f := newFakeServer(t)
	client := newTestClient(t, f)

	f.mu.Lock()
	f.profiles = []map[string]any{{"indexId": "other", "remarks": "Other Node"}}
	f.routingProfiles = []routingProfileView{{ID: "active", Remarks: "active", IsActive: true}}
	f.routingRules["active"] = []RoutingRule{{
		ID: "other", Remarks: "telegram via other", OutboundTag: "Other Node", Enabled: true,
		Domain: []string{"domain:telegram.org"},
	}}
	f.mu.Unlock()

	audit, err := client.AuditRouting(context.Background())
	if err != nil {
		t.Fatalf("AuditRouting() error = %v", err)
	}
	if len(audit.Alternate) != 1 || audit.Alternate[0].OutboundTag != "Other Node" {
		t.Fatalf("AuditRouting() alternate = %#v", audit.Alternate)
	}
	if len(audit.Direct) != 0 {
		t.Fatalf("AuditRouting() direct = %#v, want none", audit.Direct)
	}
}

func TestAuditRoutingUnknownOutboundFallsBack(t *testing.T) {
	f := newFakeServer(t)
	client := newTestClient(t, f)

	f.mu.Lock()
	f.routingProfiles = []routingProfileView{{ID: "active", Remarks: "active", IsActive: true}}
	f.routingRules["active"] = []RoutingRule{{
		ID: "missing", Remarks: "missing outbound", OutboundTag: "Missing Node", Enabled: true,
		Domain: []string{"domain:telegram.org"},
	}}
	f.mu.Unlock()

	audit, err := client.AuditRouting(context.Background())
	if err != nil {
		t.Fatalf("AuditRouting() error = %v", err)
	}
	if len(audit.Alternate) != 0 || len(audit.Direct) != 0 {
		t.Fatalf("AuditRouting() risks = %#v", audit)
	}
	if len(audit.Notes) != 1 || !strings.Contains(audit.Notes[0], "falls back") {
		t.Fatalf("AuditRouting() notes = %v, want the fallback note", audit.Notes)
	}
}

func TestAuditRoutingReportsUnknownCategories(t *testing.T) {
	f := newFakeServer(t)
	client := newTestClient(t, f)

	f.mu.Lock()
	f.routingProfiles = []routingProfileView{{ID: "active", Remarks: "active", IsActive: true}}
	f.routingRules["active"] = []RoutingRule{
		{ID: "google", Remarks: "google direct", OutboundTag: "direct", Enabled: true, Domain: []string{"geosite:google"}},
		{ID: "ru", Remarks: "ru direct", OutboundTag: "direct", Enabled: true, IP: []string{"geoip:ru"}},
	}
	f.mu.Unlock()

	audit, err := client.AuditRouting(context.Background())
	if err != nil {
		t.Fatalf("AuditRouting() error = %v", err)
	}
	if len(audit.Direct) != 0 {
		t.Fatalf("AuditRouting() direct = %#v, want none", audit.Direct)
	}
	if len(audit.Warnings) != 2 {
		t.Fatalf("AuditRouting() warnings = %v, want two", audit.Warnings)
	}
}

func TestAuditRoutingWarnsEnabledCoreTemplate(t *testing.T) {
	f := newFakeServer(t)
	client := newTestClient(t, f)

	f.mu.Lock()
	f.coreType = "xray"
	f.routingProfiles = []routingProfileView{{ID: "active", Remarks: "active", IsActive: true}}
	f.routingTemplates = []routingTemplate{{
		CoreType: "xray", Enabled: true, Config: `{"routing":{"rules":[{"outboundTag":"direct"}]}}`,
	}}
	f.mu.Unlock()

	audit, err := client.AuditRouting(context.Background())
	if err != nil {
		t.Fatalf("AuditRouting() error = %v", err)
	}
	if len(audit.Warnings) != 1 || !strings.Contains(audit.Warnings[0], "full Core config template") {
		t.Fatalf("AuditRouting() warnings = %v", audit.Warnings)
	}
}

func TestAuditRoutingNoProfilesIsProxy(t *testing.T) {
	f := newFakeServer(t)
	client := newTestClient(t, f)

	audit, err := client.AuditRouting(context.Background())
	if err != nil {
		t.Fatalf("AuditRouting() error = %v", err)
	}
	if audit.Unsafe() || audit.FinalOutbound != "proxy" {
		t.Fatalf("AuditRouting() = %#v", audit)
	}
}

func readyFakeServer(t *testing.T) (*fakeServer, *Client) {
	t.Helper()
	f := newFakeServer(t)
	client := newTestClient(t, f)
	f.mu.Lock()
	f.coreRunning = true
	f.coreType = "xray"
	f.currentProfileID = "node-a"
	f.currentProfileName = "Node A"
	f.runningProfileID = "node-a"
	f.runningProfileName = "Node A"
	f.routingProfiles = []routingProfileView{{ID: "safe", Remarks: "safe", IsActive: true}}
	f.mu.Unlock()
	return f, client
}

func TestCheckSuccess(t *testing.T) {
	f, client := readyFakeServer(t)
	socks := newFakeSOCKS(t)
	port := socks.listener.Addr().(*net.TCPAddr).Port
	f.mu.Lock()
	f.configuredProxyPort = port
	f.runningProxyPort = port
	f.mu.Unlock()

	if err := client.Check(context.Background(), socks.URL()); err != nil {
		t.Fatalf("Check() error = %v", err)
	}
	targets := socks.Targets()
	if len(targets) != 1 || targets[0] != TelegramEndpoint {
		t.Fatalf("Check() probe targets = %v, want %s", targets, TelegramEndpoint)
	}
}

func TestCheckFailures(t *testing.T) {
	t.Run("core not running", func(t *testing.T) {
		f := newFakeServer(t)
		client := newTestClient(t, f)
		f.mu.Lock()
		f.currentProfileID = "node-a"
		f.runningProfileID = "node-a"
		f.mu.Unlock()
		if err := client.Check(context.Background(), newFakeSOCKS(t).URL()); !errors.Is(err, ErrCoreNotRunning) {
			t.Fatalf("Check() error = %v, want ErrCoreNotRunning", err)
		}
	})
	t.Run("no profile", func(t *testing.T) {
		f, client := readyFakeServer(t)
		f.mu.Lock()
		f.currentProfileID = ""
		f.runningProfileID = ""
		f.mu.Unlock()
		if err := client.Check(context.Background(), newFakeSOCKS(t).URL()); !errors.Is(err, ErrNoProfile) {
			t.Fatalf("Check() error = %v, want ErrNoProfile", err)
		}
	})
	t.Run("profile mismatch", func(t *testing.T) {
		f, client := readyFakeServer(t)
		f.mu.Lock()
		f.runningProfileID = "node-b"
		f.mu.Unlock()
		if err := client.Check(context.Background(), newFakeSOCKS(t).URL()); !errors.Is(err, ErrProfileMismatch) {
			t.Fatalf("Check() error = %v, want ErrProfileMismatch", err)
		}
	})
	t.Run("direct route", func(t *testing.T) {
		f, client := readyFakeServer(t)
		f.mu.Lock()
		f.routingProfiles = []routingProfileView{{ID: "black", Remarks: "black", IsActive: true, FinalOutboundTag: "direct"}}
		f.mu.Unlock()
		if err := client.Check(context.Background(), newFakeSOCKS(t).URL()); !errors.Is(err, ErrDirectRoute) {
			t.Fatalf("Check() error = %v, want ErrDirectRoute", err)
		}
	})
	t.Run("alternate route", func(t *testing.T) {
		f, client := readyFakeServer(t)
		f.mu.Lock()
		f.profiles = []map[string]any{{"indexId": "other", "remarks": "Other Node"}}
		f.routingRules["safe"] = []RoutingRule{{
			ID: "other", Remarks: "other", OutboundTag: "Other Node", Enabled: true,
			Domain: []string{"domain:telegram.org"},
		}}
		f.mu.Unlock()
		if err := client.Check(context.Background(), newFakeSOCKS(t).URL()); !errors.Is(err, ErrAlternateRoute) {
			t.Fatalf("Check() error = %v, want ErrAlternateRoute", err)
		}
	})
	t.Run("unknown route category", func(t *testing.T) {
		f, client := readyFakeServer(t)
		f.mu.Lock()
		f.routingRules["safe"] = []RoutingRule{{
			ID: "unknown", Remarks: "custom geo category", OutboundTag: "direct", Enabled: true,
			Domain: []string{"geosite:custom-category"},
		}}
		f.mu.Unlock()
		if err := client.Check(context.Background(), newFakeSOCKS(t).URL()); !errors.Is(err, ErrRoutingAuditIncomplete) {
			t.Fatalf("Check() error = %v, want ErrRoutingAuditIncomplete", err)
		}
	})
	t.Run("enabled config template", func(t *testing.T) {
		f, client := readyFakeServer(t)
		f.mu.Lock()
		f.routingTemplates = []routingTemplate{{CoreType: "xray", Enabled: true, Config: `{"routing":{"rules":[{"outboundTag":"direct"}]}}`}}
		f.mu.Unlock()
		if err := client.Check(context.Background(), newFakeSOCKS(t).URL()); !errors.Is(err, ErrRoutingAuditIncomplete) {
			t.Fatalf("Check() error = %v, want ErrRoutingAuditIncomplete", err)
		}
	})
	t.Run("socks listener mismatch", func(t *testing.T) {
		f, client := readyFakeServer(t)
		socks := newFakeSOCKS(t)
		want := 1
		if socks.listener.Addr().(*net.TCPAddr).Port == want {
			want = 2
		}
		f.mu.Lock()
		f.configuredProxyPort = want
		f.mu.Unlock()
		if err := client.Check(context.Background(), socks.URL()); !errors.Is(err, ErrSOCKSListenerMismatch) {
			t.Fatalf("Check() error = %v, want ErrSOCKSListenerMismatch", err)
		}
	})
	t.Run("running listener port fallback", func(t *testing.T) {
		f, client := readyFakeServer(t)
		socks := newFakeSOCKS(t)
		f.mu.Lock()
		f.configuredProxyPort = 0
		f.runningProxyPort = socks.listener.Addr().(*net.TCPAddr).Port
		f.mu.Unlock()
		if err := client.Check(context.Background(), socks.URL()); err != nil {
			t.Fatalf("Check() error = %v", err)
		}
	})
	t.Run("probe rejected", func(t *testing.T) {
		_, client := readyFakeServer(t)
		socks := newFakeSOCKS(t)
		socks.mu.Lock()
		socks.reject = true
		socks.mu.Unlock()
		err := client.Check(context.Background(), socks.URL())
		if err == nil || errors.Is(err, ErrDirectRoute) || errors.Is(err, ErrAlternateRoute) {
			t.Fatalf("Check() error = %v, want probe failure", err)
		}
	})
	t.Run("invalid socks URL", func(t *testing.T) {
		_, client := readyFakeServer(t)
		if err := client.Check(context.Background(), "http://127.0.0.1:1080"); err == nil {
			t.Fatal("Check() accepted an HTTP URL as SOCKS5")
		}
	})
}

func TestDialerProbeAndHTTPClient(t *testing.T) {
	socks := newFakeSOCKS(t)
	socks.mu.Lock()
	socks.response = []byte("HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok")
	socks.mu.Unlock()

	dialer, err := NewDialer(socks.URL())
	if err != nil {
		t.Fatalf("NewDialer() error = %v", err)
	}
	if err := dialer.Probe(context.Background(), "api.telegram.org:443"); err != nil {
		t.Fatalf("Probe() error = %v", err)
	}

	client, err := NewHTTPClient(socks.URL(), 5*time.Second)
	if err != nil {
		t.Fatalf("NewHTTPClient() error = %v", err)
	}
	resp, err := client.Get("http://example.test/")
	if err != nil {
		t.Fatalf("HTTP GET through SOCKS error = %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read proxied response: %v", err)
	}
	if resp.StatusCode != http.StatusOK || string(body) != "ok" {
		t.Fatalf("proxied response = %d %q", resp.StatusCode, body)
	}

	targets := socks.Targets()
	want := []string{TelegramEndpoint, "example.test:80"}
	if len(targets) != len(want) {
		t.Fatalf("SOCKS targets = %v, want %v", targets, want)
	}
	for i := range want {
		if targets[i] != want[i] {
			t.Fatalf("SOCKS targets = %v, want %v", targets, want)
		}
	}
}

func TestDialerAuthentication(t *testing.T) {
	socks := newFakeSOCKS(t)
	socks.mu.Lock()
	socks.requireAuth = true
	socks.authUser = "vault"
	socks.authSecret = "socks-secret"
	socks.mu.Unlock()

	dialer, err := NewDialer("socks5://vault:socks-secret@" + socks.listener.Addr().String())
	if err != nil {
		t.Fatalf("NewDialer() error = %v", err)
	}
	if err := dialer.Probe(context.Background(), "api.telegram.org:443"); err != nil {
		t.Fatalf("Probe() with authentication error = %v", err)
	}
}

func TestDialerRejectsInvalidURLs(t *testing.T) {
	tests := []string{
		"",
		"http://127.0.0.1:1080",
		"socks5://127.0.0.1",
		"socks5://:1080",
		"socks5://127.0.0.1:0",
		"socks5://127.0.0.1:1080/path",
		"socks5://127.0.0.1:1080?x=1",
	}
	for _, raw := range tests {
		if _, err := NewDialer(raw); err == nil {
			t.Fatalf("NewDialer(%q) error = nil, want error", raw)
		}
	}
}

func TestProbeHonorsCanceledContext(t *testing.T) {
	socks := newFakeSOCKS(t)
	dialer, err := NewDialer(socks.URL())
	if err != nil {
		t.Fatalf("NewDialer() error = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := dialer.Probe(ctx, TelegramEndpoint); !errors.Is(err, context.Canceled) {
		t.Fatalf("Probe(canceled) error = %v, want context.Canceled", err)
	}
}
