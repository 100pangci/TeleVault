package vault

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAdminBoundary(t *testing.T) {
	t.Setenv("TV_DATA", t.TempDir())
	t.Setenv("TV_HOST", "")
	m := &management{base: defaults(""), ctx: t.Context()}
	must(t, m.initAuth())
	must(t, m.load())
	m.eventsLog = newEventStore(m.base.Data)
	m.eventsLog.emit("service_start", "")
	m.rebuild()
	defer m.shutdown()
	h := m.handler()
	var cookie *http.Cookie
	var csrf string
	post := func(path string, value any, expected int) *httptest.ResponseRecorder {
		t.Helper()
		b, e := json.Marshal(value)
		must(t, e)
		r := httptest.NewRequest("POST", "https://localhost/api/"+path, bytes.NewReader(b))
		r.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			r.AddCookie(cookie)
		}
		r.Header.Set("X-CSRF", csrf)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != expected {
			t.Fatalf("%s: %d != %d", path, w.Code, expected)
		}
		return w
	}
	post("config", input{}, 401)
	post("logs", input{}, 401)
	post("logs/export", input{}, 401)
	post("totals", input{}, 401)
	pass := rand.Text()
	post("login", map[string]any{"Create": true, "Password": pass}, 403)
	token := m.auth.setupToken
	restart := &management{base: m.base}
	must(t, restart.initAuth())
	if restart.auth.setupToken != token {
		t.Fatal("setup token changed on restart")
	}
	w := post("login", map[string]any{"Create": true, "Password": pass, "SetupToken": token}, 200)
	if _, err := os.Stat(filepath.Join(m.base.Data, "setup-token")); !os.IsNotExist(err) {
		t.Fatal("setup token not removed")
	}
	post("login", map[string]any{"Create": true, "Password": pass, "SetupToken": token}, 403)
	upgraded := &management{base: m.base}
	must(t, upgraded.initAuth())
	if upgraded.auth.Salt == "" || upgraded.auth.setupToken != "" {
		t.Fatal("admin not preserved")
	}
	cookie = w.Result().Cookies()[0]
	if !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatal("unsafe session")
	}
	b, e := os.ReadFile(filepath.Join(m.base.Data, "admin.json"))
	must(t, e)
	if bytes.Contains(b, []byte(pass)) {
		t.Fatal("plaintext credential")
	}
	post("config", input{}, 403)
	post("logs", input{}, 403)
	post("logs/export", input{}, 403)
	var s session
	must(t, json.Unmarshal(w.Body.Bytes(), &s))
	csrf = s.CSRF
	var cfg struct{ Build buildInfo }
	must(t, json.Unmarshal(post("config", input{}, 200).Body.Bytes(), &cfg))
	if cfg.Build.Version == "" || cfg.Build.Go == "" || cfg.Build.Platform == "" {
		t.Fatal("missing build metadata")
	}
	p := m.state.Current
	p.Token = rand.Text()
	p.Key = rand.Text()
	p.Step = 3
	w = post("save", input{Settings: p}, 200)
	if strings.Contains(w.Body.String(), p.Token) || strings.Contains(w.Body.String(), p.Key) {
		t.Fatal("configuration exposed credentials")
	}
	post("save", input{Settings: p}, 400)
	logResponse := post("logs/export", input{}, 200)
	for _, secret := range []string{p.Key, p.Token, pass, token, csrf} {
		if strings.Contains(logResponse.Body.String(), secret) {
			t.Fatal("secret exposed")
		}
	}
	post("logs", input{Log: logQuery{Limit: 201}}, 400)
	post("logs", map[string]any{"Log": map[string]string{"Path": "../../setup-token"}}, 400)
	post("totals", input{}, 200)
	reloaded := &management{base: m.base}
	must(t, reloaded.load())
	if reloaded.state.Current.Step != 3 || reloaded.state.Current.Token != p.Token {
		t.Fatal("lost setup state")
	}
	post("rollback", input{Settings: reloaded.state.Current}, 200)
	if m.state.Current.Step != 2 || m.state.Current.Token != "" {
		t.Fatal("rollback failed")
	}
	post("logout", input{}, 200)
	post("config", input{}, 401)
	m.auth.failures = 0
	for range 6 {
		post("login", map[string]string{"Password": "bad"}, 403)
	}
	post("login", map[string]string{"Password": pass}, 429)
}

func TestTrustedHost(t *testing.T) {
	for _, tc := range []struct {
		host, allowed string
		want          bool
	}{
		{"localhost:8086", "", true},
		{"192.168.1.23:8086", "", true},
		{"[2001:db8::1]:8086", "", true},
		{"nas.local:8086", "nas.local", true},
		{"example.com:443", "example.com:443", true},
		{"example.com:444", "example.com:443", false},
		{"evil.example:8086", "", false},
		{"user@localhost:8086", "", false},
		{"localhost:99999", "", false},
		{"localhost:abc", "", false},
	} {
		if got := trustedHost(tc.host, tc.allowed); got != tc.want {
			t.Errorf("trustedHost(%q, %q) = %v", tc.host, tc.allowed, got)
		}
	}
}
