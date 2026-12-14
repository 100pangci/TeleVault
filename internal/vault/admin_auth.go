package vault

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"televault/web"
	"time"
	"unicode/utf8"
)

type credentials struct {
	Salt string
	Hash []byte
}
type session struct {
	CSRF  string
	Until time.Time
}
type auth struct {
	sync.Mutex
	credentials
	sessions   map[string]session
	failures   int
	reset      time.Time
	setupToken string
}

func atomicJSON(path string, value any) error {
	f, e := os.CreateTemp(filepath.Dir(path), ".pending-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if e = json.NewEncoder(f).Encode(value); e == nil {
		e = f.Sync()
	}
	if closeErr := f.Close(); e == nil {
		e = closeErr
	}
	if e != nil {
		return e
	}
	if e = os.Rename(f.Name(), path); e != nil {
		return e
	}
	if d, err := os.Open(filepath.Dir(path)); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}
func readJSON(path string, dst any) error {
	data, e := os.ReadFile(path)
	if e != nil {
		return e
	}
	return json.Unmarshal(data, dst)
}
func decode(w http.ResponseWriter, r *http.Request, x any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
	d.DisallowUnknownFields()
	if d.Decode(x) != nil || d.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid", 400)
		return false
	}
	return true
}
func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
func (a *auth) current(r *http.Request) (string, session) {
	c, e := r.Cookie("tv_session")
	if e != nil {
		return "", session{}
	}
	a.Lock()
	defer a.Unlock()
	s := a.sessions[c.Value]
	if time.Now().After(s.Until) {
		delete(a.sessions, c.Value)
		return "", session{}
	}
	return c.Value, s
}
func (m *management) login(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Password   string
		Create     bool
		SetupToken string
	}
	if !decode(w, r, &in) {
		return
	}
	a := &m.auth
	a.Lock()
	defer a.Unlock()
	now := time.Now()
	if now.After(a.reset) {
		a.reset = now.Add(time.Minute)
		a.failures = 0
	}
	if a.failures >= 6 {
		http.Error(w, "limited", 429)
		return
	}
	a.failures++
	if utf8.RuneCountInString(in.Password) < 12 || utf8.RuneCountInString(in.Password) > 256 || in.Create != (a.Salt == "") {
		http.Error(w, "credentials", 403)
		return
	}
	if in.Create && (a.setupToken == "" || subtle.ConstantTimeCompare([]byte(in.SetupToken), []byte(a.setupToken)) != 1) {
		http.Error(w, "credentials", 403)
		return
	}
	salt := a.Salt
	if in.Create {
		salt = rand.Text()
	}
	hash, e := pbkdf2.Key(sha256.New, in.Password, []byte(salt), 600000, 32)
	if e != nil {
		http.Error(w, "credentials", 403)
		return
	}
	if in.Create {
		next := credentials{salt, hash}
		if atomicJSON(filepath.Join(m.base.Data, "admin.json"), next) != nil {
			http.Error(w, "save", 500)
			return
		}
		a.credentials = next
		a.setupToken = ""
		// admin.json is authoritative even if removal fails or the process crashes.
		if err := os.Remove(filepath.Join(m.base.Data, "setup-token")); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("could not remove consumed setup token file")
		}
	} else if subtle.ConstantTimeCompare(hash, a.Hash) != 1 {
		http.Error(w, "credentials", 403)
		return
	}
	a.failures = 0
	for id, s := range a.sessions {
		if now.After(s.Until) || len(a.sessions) >= 16 {
			delete(a.sessions, id)
		}
	}
	id := rand.Text()
	s := session{rand.Text(), now.Add(8 * time.Hour)}
	a.sessions[id] = s
	cookie(w, r, id, 28800)
	reply(w, s)
}
func cookie(w http.ResponseWriter, r *http.Request, id string, age int) {
	http.SetCookie(w, &http.Cookie{Name: "tv_session", Value: id, Path: "/", MaxAge: age, HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode})
}
func (m *management) handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/", web.Handler())
	mux.HandleFunc("GET /api/session", func(w http.ResponseWriter, r *http.Request) {
		_, s := m.auth.current(r)
		m.auth.Lock()
		defer m.auth.Unlock()
		reply(w, map[string]any{"Create": m.auth.Salt == "", "CSRF": s.CSRF})
	})
	mux.HandleFunc("POST /api/login", m.login)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		id, s := m.auth.current(r)
		if id == "" {
			http.Error(w, "session", 401)
			return
		}
		if r.Method == "GET" && r.URL.Path == "/api/events" {
			m.events(w, r)
			return
		}
		if r.Method != "POST" || r.Header.Get("X-CSRF") != s.CSRF {
			http.Error(w, "csrf", 403)
			return
		}
		if r.URL.Path == "/api/logout" {
			m.auth.Lock()
			delete(m.auth.sessions, id)
			m.auth.Unlock()
			cookie(w, r, "", -1)
			reply(w, true)
			return
		}
		m.action(w, r)
	})
	protected := http.NewCrossOriginProtection().Handler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; object-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		if !trustedHost(r.Host, os.Getenv("TV_HOST")) || (r.Method == "POST" && r.Header.Get("Content-Type") != "application/json") {
			http.Error(w, "origin", 403)
			return
		}
		protected.ServeHTTP(w, r)
	})
}
func (m *management) initAuth() error {
	m.auth.sessions = make(map[string]session)
	e := readJSON(filepath.Join(m.base.Data, "admin.json"), &m.auth.credentials)
	if errors.Is(e, os.ErrNotExist) {
		return m.initSetupToken()
	}
	if e != nil || len(m.auth.Hash) != 32 || m.auth.Salt == "" {
		return errors.New("invalid admin database")
	}
	return nil
}

// initSetupToken persists the token before exposing the setup endpoint. Existing
// state wins over environment changes, so restarts cannot invalidate a token.
func (m *management) initSetupToken() error {
	path := filepath.Join(m.base.Data, "setup-token")
	data, err := os.ReadFile(path)
	if err == nil {
		if len(data) < 32 || len(data) > 4096 {
			return errors.New("invalid setup token file")
		}
		m.auth.setupToken = string(data)
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	token := os.Getenv("TV_SETUP_TOKEN")
	file := os.Getenv("TV_SETUP_TOKEN_FILE")
	if token != "" && file != "" {
		return errors.New("set only one setup token source")
	}
	if file != "" {
		data, err = os.ReadFile(file)
		if err != nil {
			return err
		}
		token = strings.TrimSuffix(string(data), "\n")
		token = strings.TrimSuffix(token, "\r")
	}
	generated := token == "" && file == ""
	if generated {
		token = rand.Text() + rand.Text()
	}
	if len(token) < 32 || len(token) > 4096 {
		return errors.New("setup token must be 32 to 4096 bytes")
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(token)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(path)
		return err
	}
	m.auth.setupToken = token
	if generated {
		slog.Info("Initial administrator setup token (keep secret)", "token", token)
	}
	return nil
}

// Hostnames must be explicitly trusted: accepting arbitrary DNS names lets an
// attacker rebind their own domain to this server and bypass same-origin checks.
// IP literals cannot be rebound and work with any published port.
func trustedHost(host, allowed string) bool {
	u, err := url.Parse("http://" + host)
	if err != nil || u.Host != host || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.Hostname() == "" {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return false
		}
	} else if strings.HasSuffix(host, ":") {
		return false
	}
	name := u.Hostname()
	if strings.EqualFold(name, "localhost") {
		return true
	}
	if ip, err := netip.ParseAddr(name); err == nil {
		return ip.Zone() == ""
	}
	for _, entry := range strings.Split(allowed, ",") {
		entry = strings.TrimSpace(entry)
		if entry != "" && (strings.EqualFold(host, entry) || strings.EqualFold(name, entry)) {
			return true
		}
	}
	return false
}
