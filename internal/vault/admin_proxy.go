package vault

import (
	"context"
	"encoding/json"
	"errors"
	"televault/internal/proxy"
	"time"
)

type proxySummary struct {
	Version, Node, NodeID string
	Healthy               bool
}

func (s *service) proxySummary(ctx context.Context) proxySummary {
	status, e := s.api.Status(ctx)
	if e != nil {
		return proxySummary{}
	}
	if status.WebVersion == "" {
		status.WebVersion, _ = s.api.Version(ctx)
	}
	return proxySummary{Version: status.WebVersion, Node: status.RunningProfileName, NodeID: status.RunningProfileID, Healthy: s.health(ctx) == nil}
}
func (m *management) proxyCheck(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	v := m.s.proxySummary(ctx)
	m.info["Proxy"] = v
	m.proxyRevision++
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
		// Refresh the actual running ID when the node list is loaded. A
		// duplicate display name must never be treated as a selection.
		if status, err := s.api.Status(ctx); err == nil {
			old, _ := m.info["Proxy"].(proxySummary)
			m.info["Proxy"] = proxySummary{Version: status.WebVersion, Node: status.RunningProfileName, NodeID: status.RunningProfileID, Healthy: status.CoreRunning && old.NodeID == status.RunningProfileID && old.Healthy}
			m.proxyRevision++
		}
		return nodes, nil
	case "switch", "subscribe", "refresh":
		if m.loginFlow.active() {
			return nil, invalid
		}
		m.proxyRevision++
		delete(m.info, "Proxy") // a failed mutation must not leave a stale active node
		if m.state.Enabled {
			m.stop()
			defer func() {
				summary, ok := m.info["Proxy"]
				m.rebuild()
				if ok {
					m.info["Proxy"] = summary
				}
			}()
		}
		if op == "subscribe" || op == "refresh" {
			var e error
			if op == "subscribe" {
				e = s.api.Subscribe(ctx, in.Value)
			} else {
				e = s.api.RefreshSubscriptions(ctx)
			}
			if e != nil {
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
		revision := m.proxyRevision
		key, _ := m.secrets(m.state.Current)
		m.mu.Unlock()
		ctx, cancel := context.WithTimeout(m.ctx, 18*time.Second)
		v, _ := s.Version(ctx)
		var summary proxySummary
		var subscriptions proxy.SubscriptionStatus
		var subscriptionOK bool
		if key != "" {
			// Configure legacy subscriptions only while this is still the active
			// management client, serialized with manual proxy mutations.
			if m.mu.TryLock() {
				if s == m.s && !m.loginFlow.active() {
					scheduleCtx, scheduleCancel := context.WithTimeout(m.ctx, 5*time.Second)
					_ = s.api.EnsureSubscriptionSchedule(scheduleCtx)
					scheduleCancel()
				}
				m.mu.Unlock()
			}
			summary = s.proxySummary(ctx)
			if status, err := s.api.SubscriptionStatus(ctx); err == nil {
				subscriptions = status
				subscriptionOK = true
			}
		}
		cancel()
		m.mu.Lock()
		if s == m.s {
			m.info["TDL"] = v
			if revision == m.proxyRevision {
				m.info["Proxy"] = summary
				if subscriptionOK {
					if old, ok := m.info["Subscriptions"].(proxy.SubscriptionStatus); ok && old.LastUpdate > 0 && subscriptions.LastUpdate > old.LastUpdate {
						m.eventsLog.emit("proxy_auto_refresh", "")
					}
					m.info["Subscriptions"] = subscriptions
				}
			}
		}
		m.mu.Unlock()
		wait(m.ctx, 15*time.Second)
	}
}
