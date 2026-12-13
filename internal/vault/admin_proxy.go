package vault

import (
	"context"
	"encoding/json"
	"errors"
	"televault/internal/storage"
	"time"
)

type proxySummary struct {
	Version, Node string
	Healthy       bool
}

func (s *service) proxySummary(ctx context.Context) proxySummary {
	status, e := s.api.Status(ctx)
	if e != nil {
		return proxySummary{}
	}
	if status.WebVersion == "" {
		status.WebVersion, _ = s.api.Version(ctx)
	}
	return proxySummary{Version: status.WebVersion, Node: status.RunningProfileName, Healthy: s.health(ctx) == nil}
}
func (m *management) proxyCheck(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	v := m.s.proxySummary(ctx)
	m.info["Proxy"] = v
	if !v.Healthy {
		return errors.New("proxy")
	}
	return nil
}
func (m *management) proxyAction(ctx context.Context, op string, in input) (any, error) {
	s := m.s
	switch op {
	case "nodes":
		raw, e := s.api.Nodes(ctx)
		if e != nil {
			return nil, e
		}
		// Do not return credentials, server details or subscription URLs.
		var profiles []struct{ IndexID, Remarks string }
		if e = json.Unmarshal([]byte(raw), &profiles); e != nil {
			return nil, e
		}
		type node struct{ ID, Name string }
		nodes := make([]node, 0, len(profiles))
		for _, p := range profiles {
			nodes = append(nodes, node{p.IndexID, p.Remarks})
		}
		return nodes, nil
	case "switch", "subscribe":
		if m.loginFlow.active() {
			return nil, invalid
		}
		if m.state.Enabled {
			m.stop()
			defer m.rebuild()
		}
		if op == "subscribe" {
			if e := s.api.Subscribe(ctx, in.Value); e != nil {
				return nil, e
			}
			_ = m.proxyCheck(ctx) // A first subscription can precede node selection.
			return true, nil
		}
		if e := s.api.Switch(ctx, in.Value); e != nil {
			return nil, e
		}
	case "test":
	default:
		return nil, invalid
	}
	return true, m.proxyCheck(ctx)
}

// Probe external services outside the management lock. Results from a retired
// configuration must never overwrite the new service's snapshot.
func (m *management) observe() {
	for m.ctx.Err() == nil {
		m.mu.Lock()
		s := m.s
		key, _ := m.secrets(m.state.Current)
		m.mu.Unlock()
		ctx, cancel := context.WithTimeout(m.ctx, 18*time.Second)
		v, _ := s.Version(ctx)
		report, _ := storage.Status(ctx, s.Socket)
		var summary proxySummary
		if key != "" {
			summary = s.proxySummary(ctx)
		}
		cancel()
		m.mu.Lock()
		if s == m.s {
			m.info["TDL"] = v
			m.info["Storage"] = report
			m.info["Proxy"] = summary
		}
		m.mu.Unlock()
		wait(m.ctx, 15*time.Second)
	}
}
