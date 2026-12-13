package vault

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Only these application settings are writable over HTTP. Executables, sockets,
// session locations and the set of stage mounts belong to the deployment.
type settings struct {
	Revision                      uint64
	Step                          int
	WebAPI, Socks, Backend, Stage string
	Owner                         int64
	Users                         []int64
	Threads, Limit                int
	MaxBytes, ReserveBytes        int64
	Key, Token                    string
}
type versions struct {
	Schema   int
	Current  settings
	Previous *settings
	Enabled  bool
}

func defaults(path string) Config {
	c, err := Load(path)
	if err != nil {
		c = Config{Data: "/data", Stage: "/staging", Socket: "/run/televault/agent.sock", Backend: "media", TDL: "/opt/tdl/tdl", Namespace: "vault", Socks: "socks5://v2rayn:10808", WebAPI: "http://v2rayn:5080", BotSecret: "/run/secrets/bot", APISecret: "/run/secrets/webapi", Threads: 4, Limit: 2, MaxBytes: 50 << 30, ReserveBytes: 5 << 30}
	}
	if dir := os.Getenv("TV_DATA"); dir != "" {
		c.Data = dir
	}
	if vol := filepath.VolumeName(c.Data); vol != "" {
		for _, p := range []*string{&c.Stage, &c.Socket, &c.TDL, &c.BotSecret, &c.APISecret} {
			if !filepath.IsAbs(*p) {
				*p = filepath.FromSlash(vol + *p)
			}
		}
	}
	return c
}
func (m *management) load() error {
	c := m.base
	m.stages = []string{c.Stage}
	for _, dir := range filepath.SplitList(os.Getenv("TV_STAGES")) {
		if dir != "" && !slices.Contains(m.stages, dir) {
			m.stages = append(m.stages, dir)
		}
	}
	m.path = filepath.Join(c.Data, "management.json")
	e := readJSON(m.path, &m.state)
	if errors.Is(e, os.ErrNotExist) {
		m.state = versions{Schema: 1, Current: settings{Revision: 1, Step: 2, WebAPI: c.WebAPI, Socks: c.Socks, Backend: c.Backend, Stage: c.Stage, Owner: c.Owner, Users: c.Users, Threads: c.Threads, Limit: c.Limit, MaxBytes: c.MaxBytes, ReserveBytes: c.ReserveBytes}}
		m.state.Enabled = c.Owner > 0
		return nil
	}
	if e != nil || m.state.Schema != 1 || m.validate(m.state.Current) != nil {
		return errors.New("invalid management configuration")
	}
	return nil
}
func (m *management) config(p settings) Config {
	c := m.base
	c.WebAPI = p.WebAPI
	c.Socks = p.Socks
	c.Owner = p.Owner
	c.Users = p.Users
	c.Threads = p.Threads
	c.Limit = p.Limit
	c.Stage = p.Stage
	c.MaxBytes = p.MaxBytes
	c.ReserveBytes = p.ReserveBytes
	c.Backend = p.Backend
	return c
}
func (m *management) validate(p settings) error {
	if p.Step < 2 || p.Step > 10 || len(p.Users) > 256 || len(p.Key) > 8192 || len(p.Token) > 256 || strings.ContainsAny(p.Token, "/\r\n ?#") || !slices.Contains(m.stages, p.Stage) {
		return invalid
	}
	c := m.config(p)
	if c.Owner == 0 {
		c.Owner = 1
		c.Users = append(slices.Clone(c.Users), 1)
	}
	_, e := c.validate()
	return e
}
func (m *management) secrets(p settings) (string, string) {
	key, token := p.Key, p.Token
	if key == "" && p.WebAPI == m.base.WebAPI {
		key, _ = secret(m.base.APISecret)
	}
	if token == "" {
		token, _ = secret(m.base.BotSecret)
	}
	return key, token
}
func (m *management) persist(v versions) error {
	if e := atomicJSON(m.path, v); e != nil {
		return e
	}
	m.state = v
	return nil
}
func (m *management) save(p settings, rollback bool) error {
	old := m.state.Current
	if p.Revision != old.Revision {
		return errors.New("conflict")
	}
	if rollback {
		if m.state.Previous == nil {
			return invalid
		}
		p = *m.state.Previous
	} else {
		p.Key = strings.TrimSpace(p.Key)
		p.Token = strings.TrimSpace(p.Token)
		if p.Key == "" && p.WebAPI == old.WebAPI {
			p.Key = old.Key
		}
		if p.Token == "" {
			p.Token = old.Token
		}
	}
	if m.state.Enabled && (p.Owner == 0 || p.Owner != old.Owner) {
		return invalid
	}
	if m.validate(p) != nil {
		return invalid
	}
	if old.Stage != p.Stage && m.s != nil && m.s.q.DB != nil {
		var n int
		if m.s.q.QueryRow(`SELECT COUNT(*) FROM jobs WHERE state!='COMPLETED'`).Scan(&n) != nil || n != 0 {
			return errors.New("stage_busy")
		}
	}
	p.Revision = old.Revision + 1
	return m.persist(versions{Schema: 1, Current: p, Previous: &old, Enabled: m.state.Enabled})
}
