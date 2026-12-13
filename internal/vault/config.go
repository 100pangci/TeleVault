package vault

import (
	"context"
	"errors"
	"github.com/pelletier/go-toml/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Data, Stage, Backend, TDL, Namespace, Socks, WebAPI, BotSecret, APISecret string
	Owner                                                                     int64
	Users                                                                     []int64
	Threads, Limit                                                            int
	MaxBytes, ReserveBytes                                                    int64
}

var ident = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

func Load(path string) (Config, error) {
	var legacy struct {
		Config
		Socket string
	} // Accept but ignore the obsolete TOML key.
	c := Config{}
	f, e := os.Open(path)
	if e != nil {
		return c, e
	}
	defer f.Close()
	if toml.NewDecoder(f).DisallowUnknownFields().Decode(&legacy) != nil {
		return c, errors.New("invalid TOML configuration")
	}
	return legacy.Config.validate()
}
func (c Config) validate() (Config, error) {
	for _, p := range []string{c.Data, c.Stage, c.BotSecret, c.APISecret, c.TDL} {
		if !filepath.IsAbs(p) || filepath.Clean(p) != p || filepath.Dir(p) == p || strings.ContainsAny(p, ",\x00\r\n") {
			return c, errors.New("expected absolute normalized paths")
		}
	}
	for _, p := range []string{c.Data, c.BotSecret, c.APISecret, c.TDL} {
		if p == c.Stage || strings.HasPrefix(p, c.Stage+string(filepath.Separator)) {
			return c, errors.New("stage must be isolated")
		}
	}
	if !ident.MatchString(c.Namespace) || !ident.MatchString(c.Backend) || c.Limit < 1 || c.Limit > 16 || c.Threads < 1 || c.Threads > 32 || c.MaxBytes <= 0 || c.ReserveBytes < 0 || c.Owner <= 0 || !slices.Contains(c.Users, c.Owner) {
		return c, errors.New("invalid owner, namespace, limits or backend")
	}
	for _, id := range c.Users {
		if id <= 0 {
			return c, errors.New("invalid user ID")
		}
	}
	for _, s := range []string{c.Socks, c.WebAPI} {
		u, err := url.Parse(s)
		if err != nil || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
			return c, errors.New("invalid proxy endpoint")
		}
		p, err := strconv.Atoi(u.Port())
		if err != nil || p < 1 || p > 65535 {
			return c, errors.New("explicit proxy ports required")
		}
	}
	if !strings.HasPrefix(c.Socks, "socks5://") || !(strings.HasPrefix(c.WebAPI, "http://") || strings.HasPrefix(c.WebAPI, "https://")) {
		return c, errors.New("SOCKS5 and WebAPI required")
	}
	return c, nil
}
func secret(path string) (string, error) {
	s, e := os.Lstat(path)
	if e != nil || !s.Mode().IsRegular() || s.Mode().Perm()&0077 != 0 || s.Size() > 8192 {
		return "", errors.New("secret must be private regular file")
	}
	v, e := os.ReadFile(path)
	if e != nil || len(strings.TrimSpace(string(v))) == 0 {
		return "", errors.New("unreadable secret")
	}
	return strings.TrimSpace(string(v)), nil
}
func (c Config) httpClient() *http.Client {
	u, _ := url.Parse(c.Socks)
	return &http.Client{Timeout: 55 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(u), DialContext: (&net.Dialer{Timeout: 10 * time.Second}).DialContext, TLSHandshakeTimeout: 10 * time.Second}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
func probe(ctx context.Context, h *http.Client) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	r, _ := http.NewRequestWithContext(ctx, "HEAD", "https://api.telegram.org/", nil)
	res, e := h.Do(r)
	if e != nil {
		return e
	}
	res.Body.Close()
	if res.StatusCode >= 500 {
		return errors.New("telegram unavailable")
	}
	return nil
}
