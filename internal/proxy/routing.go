package proxy

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// telegramDomains are the base domains used by the Bot API, tdl, and Telegram
// clients. Matching is suffix-based, so api.telegram.org and t.me are covered.
var telegramDomains = []string{
	"telegram.org",
	"telegram.me",
	"telegram.dog",
	"t.me",
	"telegra.ph",
	"tdesktop.com",
	"telesco.pe",
	"tg.dev",
	"cdn-telegram.org",
	"telegram-cdn.org",
}

// telegramHosts are representative host names used when a rule contains a
// regular expression. Regexes cannot be evaluated against an open-ended suffix
// set, so the audit checks the common Bot API and client hosts explicitly.
var telegramHosts = append([]string{
	"api.telegram.org",
	"core.telegram.org",
	"web.telegram.org",
	"my.telegram.org",
}, telegramDomains...)

// telegramPorts are the TCP ports Telegram clients commonly use. The Bot API
// uses 443; MTProto also uses 80 and 5222.
var telegramPorts = []int{80, 443, 5222}

// telegramCIDRs are Telegram's published address ranges. The list is
// intentionally explicit: geosite/geoip categories that cannot be resolved
// locally are reported as audit warnings instead of being guessed.
var telegramCIDRs = mustCIDRs(
	"91.108.4.0/22",
	"91.108.8.0/22",
	"91.108.12.0/22",
	"91.108.16.0/22",
	"91.108.56.0/22",
	"149.154.160.0/20",
	"91.105.192.0/23",
	"95.161.64.0/20",
	"185.76.151.0/24",
	"2001:67c:4e8::/48",
	"2001:b28:f23c::/48",
	"2a0a:f280::/32",
)

// RoutingRule is the routing-rule subset returned by
// GET /api/settings/routing-profiles/{id}/rules.
type RoutingRule struct {
	ID          string   `json:"id"`
	Remarks     string   `json:"remarks"`
	OutboundTag string   `json:"outboundTag"`
	Enabled     bool     `json:"enabled"`
	RuleType    string   `json:"ruleType"`
	Domain      []string `json:"domain"`
	IP          []string `json:"ip"`
	Port        string   `json:"port"`
	Network     string   `json:"network"`
	Protocol    []string `json:"protocol"`
	InboundTag  []string `json:"inboundTag"`
	Process     []string `json:"process"`
}

func (r RoutingRule) isDNS() bool {
	return strings.EqualFold(strings.TrimSpace(r.RuleType), "dns")
}

// RoutingRisk is one enabled rule (or the final outbound) that can send
// Telegram traffic outside the selected proxy node.
type RoutingRisk struct {
	RuleID      string
	Remarks     string
	OutboundTag string
	Reason      string
}

// RoutingAudit describes the active v2rayN routing profile and whether it can
// bypass the selected node for Telegram traffic. Direct and Alternate are
// leaks; Blocked rules do not leak but make Telegram unreachable. Warnings
// list rules that cannot be evaluated locally, such as unknown geosite/geoip
// categories.
type RoutingAudit struct {
	ProfileID     string
	ProfileName   string
	FinalOutbound string
	Rules         []RoutingRule
	Direct        []RoutingRisk
	Alternate     []RoutingRisk
	Blocked       []RoutingRisk
	Warnings      []string
	Notes         []string
}

// Unsafe reports whether the audit found a direct or alternate outbound for
// Telegram traffic. Check uses this to fail closed.
func (a RoutingAudit) Unsafe() bool {
	return len(a.Direct) > 0 || len(a.Alternate) > 0
}

type routingProfileView struct {
	ID               string `json:"id"`
	Remarks          string `json:"remarks"`
	RuleSet          string `json:"ruleSet"`
	FinalOutboundTag string `json:"finalOutboundTag"`
	Sort             int    `json:"sort"`
	IsActive         bool   `json:"isActive"`
	Enabled          bool   `json:"enabled"`
}

// AuditRouting inspects the active routing profile. It reports rules that
// match Telegram domains, Telegram address ranges, or all destinations and
// that use the direct outbound or an outbound other than "proxy".
//
// The check is static and deliberately conservative: it treats domain and IP
// conditions as alternatives, treats process-scoped rules as possible matches,
// and reports geosite/geoip categories it cannot resolve as warnings. A live
// SOCKS probe is still required to prove reachability; Check combines both.
func (c *Client) AuditRouting(ctx context.Context) (RoutingAudit, error) {
	var audit RoutingAudit

	status, err := c.Status(ctx)
	if err != nil {
		return audit, err
	}

	profiles, err := c.routingProfiles(ctx)
	if err != nil {
		return audit, err
	}
	active := selectRoutingProfile(profiles)
	audit.FinalOutbound = "proxy"
	var rules []RoutingRule
	if active != nil {
		audit.ProfileID = active.ID
		audit.ProfileName = active.Remarks
		audit.FinalOutbound = normalizeOutbound(active.FinalOutboundTag)

		rules, err = c.routingRules(ctx, active.ID)
		if err != nil {
			return audit, err
		}
		audit.Rules = rules
	}

	remarks, remarkErr := c.profileRemarks(ctx)
	if remarkErr != nil {
		audit.Warnings = append(audit.Warnings,
			"cannot list profiles to resolve outbound tags: "+remarkErr.Error())
	}

	templates, templateErr := c.routingTemplates(ctx)
	if templateErr != nil {
		audit.Warnings = append(audit.Warnings,
			"cannot inspect full Core config templates: "+templateErr.Error())
	} else {
		for _, template := range templates {
			if !template.Enabled || !strings.EqualFold(template.CoreType, status.CoreType) {
				continue
			}
			if strings.TrimSpace(template.Config) != "" || strings.TrimSpace(template.TunConfig) != "" {
				audit.Warnings = append(audit.Warnings, fmt.Sprintf(
					"enabled %s full Core config template may replace the audited routing profile",
					template.CoreType))
			}
		}
	}

	switch audit.FinalOutbound {
	case "proxy":
	case "direct":
		audit.Direct = append(audit.Direct, RoutingRisk{
			OutboundTag: "direct",
			Reason:      "final outbound is direct",
		})
	case "block":
		audit.Blocked = append(audit.Blocked, RoutingRisk{
			OutboundTag: "block",
			Reason:      "final outbound is block",
		})
	default:
		if remarks[audit.FinalOutbound] {
			audit.Alternate = append(audit.Alternate, RoutingRisk{
				OutboundTag: audit.FinalOutbound,
				Reason: fmt.Sprintf("final outbound routes through profile %q instead of the selected profile",
					audit.FinalOutbound),
			})
		} else {
			audit.Notes = append(audit.Notes, fmt.Sprintf(
				"final outbound tag %q does not match a profile; v2rayN falls back to the proxy outbound",
				audit.FinalOutbound))
		}
	}

	for _, rule := range rules {
		if !rule.Enabled || rule.isDNS() {
			continue
		}
		outbound := normalizeOutbound(rule.OutboundTag)
		if outbound == "proxy" {
			continue
		}

		match, unresolved := ruleMatchesTelegram(rule)
		if unresolved != "" {
			audit.Warnings = append(audit.Warnings, fmt.Sprintf("rule %q: %s",
				ruleLabel(rule), unresolved))
		}
		if !match {
			continue
		}

		risk := RoutingRisk{
			RuleID:      rule.ID,
			Remarks:     rule.Remarks,
			OutboundTag: outbound,
		}
		switch outbound {
		case "direct":
			risk.Reason = "matches Telegram traffic and uses the direct outbound"
			audit.Direct = append(audit.Direct, risk)
		case "block":
			risk.Reason = "matches Telegram traffic and uses the block outbound"
			audit.Blocked = append(audit.Blocked, risk)
		default:
			if remarks[outbound] {
				risk.Reason = fmt.Sprintf(
					"matches Telegram traffic and routes through profile %q instead of the selected profile",
					outbound)
				audit.Alternate = append(audit.Alternate, risk)
			} else {
				audit.Notes = append(audit.Notes, fmt.Sprintf(
					"rule %q uses outbound tag %q, which does not match a profile; v2rayN falls back to the proxy outbound",
					ruleLabel(rule), outbound))
			}
		}
	}

	return audit, nil
}

func (c *Client) routingProfiles(ctx context.Context) ([]routingProfileView, error) {
	data, err := c.doJSON(ctx, http.MethodGet, "/api/settings/routing-profiles", nil, nil, true)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || string(data) == "null" {
		return nil, nil
	}

	var profiles []routingProfileView
	if err := json.Unmarshal(data, &profiles); err != nil {
		return nil, fmt.Errorf("proxy: invalid /api/settings/routing-profiles response: %w", err)
	}
	return profiles, nil
}

type routingTemplate struct {
	CoreType  string `json:"coreType"`
	Enabled   bool   `json:"enabled"`
	Config    string `json:"config"`
	TunConfig string `json:"tunConfig"`
}

func (c *Client) routingTemplates(ctx context.Context) ([]routingTemplate, error) {
	data, err := c.doJSON(ctx, http.MethodGet, "/api/settings/core-templates", nil, nil, true)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || string(data) == "null" {
		return nil, nil
	}
	var templates []routingTemplate
	if err := json.Unmarshal(data, &templates); err != nil {
		return nil, fmt.Errorf("proxy: invalid /api/settings/core-templates response: %w", err)
	}
	return templates, nil
}

func (c *Client) routingRules(ctx context.Context, id string) ([]RoutingRule, error) {
	path := "/api/settings/routing-profiles/" + urlPathEscape(id) + "/rules"
	data, err := c.doJSON(ctx, http.MethodGet, path, nil, nil, true)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || string(data) == "null" {
		return nil, nil
	}

	var rules []RoutingRule
	if err := json.Unmarshal(data, &rules); err != nil {
		return nil, fmt.Errorf("proxy: invalid routing rules response: %w", err)
	}
	return rules, nil
}

func (c *Client) profileRemarks(ctx context.Context) (map[string]bool, error) {
	raw, err := c.Nodes(ctx)
	if err != nil {
		return nil, err
	}

	var profiles []struct {
		Remarks string `json:"remarks"`
	}
	if err := json.Unmarshal([]byte(raw), &profiles); err != nil {
		return nil, fmt.Errorf("proxy: invalid profiles response: %w", err)
	}
	remarks := make(map[string]bool, len(profiles))
	for _, profile := range profiles {
		if name := strings.TrimSpace(profile.Remarks); name != "" {
			remarks[name] = true
		}
	}
	return remarks, nil
}

func selectRoutingProfile(profiles []routingProfileView) *routingProfileView {
	for i := range profiles {
		if profiles[i].IsActive {
			return &profiles[i]
		}
	}
	if len(profiles) > 0 {
		// v2rayN falls back to the first stored profile when none is active.
		return &profiles[0]
	}
	return nil
}

func normalizeOutbound(tag string) string {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return "proxy"
	}
	return tag
}

func ruleLabel(rule RoutingRule) string {
	if remarks := strings.TrimSpace(rule.Remarks); remarks != "" {
		return remarks
	}
	if id := strings.TrimSpace(rule.ID); id != "" {
		return id
	}
	return "unnamed"
}

// ruleMatchesTelegram reports whether an enabled routing rule can match
// Telegram traffic originating from the local SOCKS inbound. The second return
// value is a non-empty explanation when part of the rule cannot be evaluated.
func ruleMatchesTelegram(rule RoutingRule) (bool, string) {
	if len(rule.InboundTag) > 0 && !containsFold(rule.InboundTag, "socks", "mixed") {
		return false, ""
	}
	if !networkMatches(rule.Network) {
		return false, ""
	}
	if !portMatches(rule.Port, telegramPorts) {
		return false, ""
	}

	protocolOK, protocolUnknown := protocolMatches(rule.Protocol)
	if !protocolOK {
		return false, ""
	}

	hasDomain := len(rule.Domain) > 0
	hasIP := len(rule.IP) > 0
	hasProcess := len(rule.Process) > 0

	if !hasDomain && !hasIP {
		if hasProcess {
			return true, "process-scoped rule cannot be evaluated exactly; treated as matching"
		}
		return true, ""
	}

	var unresolved []string
	if protocolUnknown != "" {
		unresolved = append(unresolved, protocolUnknown)
	}
	if hasDomain {
		match, unknown := domainsMatchTelegram(rule.Domain)
		if match {
			return true, strings.Join(unresolved, "; ")
		}
		unresolved = append(unresolved, unknown...)
	}
	if hasIP {
		match, unknown := ipsMatchTelegram(rule.IP)
		if match {
			return true, strings.Join(unresolved, "; ")
		}
		unresolved = append(unresolved, unknown...)
	}
	if len(unresolved) > 0 {
		return false, "cannot evaluate " + strings.Join(unresolved, ", ")
	}
	return false, ""
}

func networkMatches(network string) bool {
	network = strings.TrimSpace(network)
	if network == "" {
		return true
	}
	for _, part := range strings.FieldsFunc(network, func(r rune) bool {
		return r == ',' || r == ' '
	}) {
		switch strings.ToLower(part) {
		case "tcp", "udp":
			return true
		}
	}
	// Unknown values are treated as possibly matching instead of silently
	// disabling the rule.
	return true
}

func portMatches(spec string, ports []int) bool {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return true
	}

	matched := false
	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		low, high, ok := parsePortRange(part)
		if !ok {
			// A malformed rule is not evidence of safety.
			return true
		}
		for _, port := range ports {
			if port >= low && port <= high {
				matched = true
				break
			}
		}
	}
	return matched
}

func parsePortRange(part string) (int, int, bool) {
	if lowText, highText, found := strings.Cut(part, "-"); found {
		low, err := parsePort(lowText)
		if err != nil {
			return 0, 0, false
		}
		high, err := parsePort(highText)
		if err != nil || high < low {
			return 0, 0, false
		}
		return low, high, true
	}
	port, err := parsePort(part)
	if err != nil {
		return 0, 0, false
	}
	return port, port, true
}

func parsePort(text string) (int, error) {
	port, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil {
		return 0, err
	}
	if port < 0 || port > 65535 {
		return 0, fmt.Errorf("port out of range")
	}
	return port, nil
}

func protocolMatches(protocols []string) (bool, string) {
	if len(protocols) == 0 {
		return true, ""
	}
	var unknown []string
	for _, raw := range protocols {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "tls", "http", "quic", "fakedns":
			return true, ""
		case "bittorrent":
			// Telegram is not BitTorrent traffic.
		default:
			if value := strings.TrimSpace(raw); value != "" {
				unknown = append(unknown, value)
			}
		}
	}
	if len(unknown) > 0 {
		return true, "unknown protocol matcher(s) " + strings.Join(unknown, ", ")
	}
	return false, ""
}

func domainsMatchTelegram(entries []string) (bool, []string) {
	var unknown []string
	for _, raw := range entries {
		entry := strings.ToLower(strings.TrimSpace(raw))
		if entry == "" || strings.HasPrefix(entry, "#") {
			continue
		}

		switch {
		case strings.HasPrefix(entry, "geosite:"):
			category := strings.TrimPrefix(entry, "geosite:")
			if index := strings.IndexByte(category, '@'); index >= 0 {
				category = category[:index]
			}
			switch category {
			case "telegram", "gfw", "greatfire", "geolocation-!cn":
				return true, unknown
			case "cn", "private", "category-ads", "category-ads-all":
				// Known not to contain Telegram.
			default:
				unknown = append(unknown, "geosite:"+category)
			}
		case strings.HasPrefix(entry, "ext:"):
			unknown = append(unknown, entry)
		case strings.HasPrefix(entry, "full:"):
			if telegramDomainSuffix(strings.TrimPrefix(entry, "full:")) {
				return true, unknown
			}
		case strings.HasPrefix(entry, "domain:"):
			if telegramDomainSuffix(strings.TrimPrefix(entry, "domain:")) {
				return true, unknown
			}
		case strings.HasPrefix(entry, "keyword:"):
			if telegramDomainContains(strings.TrimPrefix(entry, "keyword:")) {
				return true, unknown
			}
		case strings.HasPrefix(entry, "regexp:"), strings.HasPrefix(entry, "regex:"):
			pattern := strings.TrimPrefix(strings.TrimPrefix(entry, "regexp:"), "regex:")
			expression, err := regexp.Compile(pattern)
			if err != nil {
				unknown = append(unknown, entry)
				continue
			}
			for _, host := range telegramHosts {
				if expression.MatchString(host) {
					return true, unknown
				}
			}
		case strings.HasPrefix(entry, "dotless:"):
			// Telegram domains contain dots.
		default:
			if telegramDomainSuffix(entry) {
				return true, unknown
			}
		}
	}
	return false, unknown
}

func telegramDomainSuffix(suffix string) bool {
	suffix = strings.TrimPrefix(strings.TrimSpace(suffix), ".")
	if suffix == "" {
		return false
	}
	for _, domain := range telegramDomains {
		if domain == suffix || strings.HasSuffix(domain, "."+suffix) || strings.HasSuffix(suffix, "."+domain) {
			return true
		}
	}
	return false
}

func telegramDomainContains(keyword string) bool {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return false
	}
	for _, domain := range telegramDomains {
		if strings.Contains(domain, keyword) {
			return true
		}
	}
	return false
}

func ipsMatchTelegram(entries []string) (bool, []string) {
	var unknown []string
	for _, raw := range entries {
		entry := strings.ToLower(strings.TrimSpace(raw))
		if entry == "" || strings.HasPrefix(entry, "#") {
			continue
		}

		if strings.HasPrefix(entry, "geoip:") {
			category := strings.TrimPrefix(entry, "geoip:")
			switch category {
			case "telegram", "!cn", "geolocation-!cn":
				return true, unknown
			case "private", "cn":
				// Known not to contain Telegram.
			default:
				unknown = append(unknown, "geoip:"+category)
			}
			continue
		}
		if strings.HasPrefix(entry, "ext:") {
			unknown = append(unknown, entry)
			continue
		}

		if _, network, err := net.ParseCIDR(entry); err == nil {
			if cidrOverlapsTelegram(network) {
				return true, unknown
			}
			continue
		}
		if ip := net.ParseIP(entry); ip != nil {
			if ipInTelegram(ip) {
				return true, unknown
			}
			continue
		}
		unknown = append(unknown, entry)
	}
	return false, unknown
}

func cidrOverlapsTelegram(network *net.IPNet) bool {
	for _, telegram := range telegramCIDRs {
		if network.Contains(telegram.IP) || telegram.Contains(network.IP) {
			return true
		}
	}
	return false
}

func ipInTelegram(ip net.IP) bool {
	for _, network := range telegramCIDRs {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

func containsFold(values []string, candidates ...string) bool {
	for _, value := range values {
		for _, candidate := range candidates {
			if strings.EqualFold(strings.TrimSpace(value), candidate) {
				return true
			}
		}
	}
	return false
}

func mustCIDRs(values ...string) []*net.IPNet {
	networks := make([]*net.IPNet, 0, len(values))
	for _, value := range values {
		_, network, err := net.ParseCIDR(value)
		if err != nil {
			panic("proxy: invalid Telegram CIDR " + value)
		}
		networks = append(networks, network)
	}
	return networks
}

func urlPathEscape(value string) string {
	return url.PathEscape(value)
}
