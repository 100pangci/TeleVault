package vault

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Source contains only validated peer names/IDs. Never pass user supplied flags to tdl.
type Source struct {
	Peer       string   `json:"peer"`
	Topic      int      `json:"topic,omitempty"`
	First      int      `json:"first,omitempty"`
	Last       int      `json:"last,omitempty"`
	Mode       string   `json:"mode,omitempty"`
	Extensions string   `json:"extensions,omitempty"`
	Album      bool     `json:"album,omitempty"`
	Forward    *Forward `json:"forward,omitempty"`
}

type Forward struct {
	BotID   int64  `json:"bot_id"`
	Size    int64  `json:"size,omitempty"`
	Date    int    `json:"date"`
	Update  int    `json:"update"`
	Name    string `json:"name,omitempty"`
	Caption string `json:"caption,omitempty"`
	Photo   bool   `json:"photo,omitempty"`
}

// sourceKey mirrors the original untagged Source encoding. The dedup key must
// stay stable across JSON tag changes so upgrades do not duplicate active jobs.
type sourceKey struct {
	Peer       string
	Topic      int
	First      int
	Last       int
	Mode       string
	Extensions string
	Album      bool
	Forward    *forwardKey
}

type forwardKey struct {
	BotID        int64
	Size         int64
	Date, Update int
	Name         string
	Caption      string
	Photo        bool
}

func (s Source) keyJSON() []byte {
	k := sourceKey{Peer: s.Peer, Topic: s.Topic, First: s.First, Last: s.Last, Mode: s.Mode, Extensions: s.Extensions, Album: s.Album}
	if f := s.Forward; f != nil {
		k.Forward = &forwardKey{BotID: f.BotID, Size: f.Size, Date: f.Date, Update: f.Update, Name: f.Name, Caption: f.Caption, Photo: f.Photo}
	}
	b, _ := json.Marshal(k)
	return b
}

var link = regexp.MustCompile(`^https://t\.me/([a-zA-Z][a-zA-Z0-9_]{3,31}|c/[1-9][0-9]{0,15})(?:/([1-9][0-9]{0,9}))?(?:/([1-9][0-9]{0,9}))?/?$`)
var extensions = regexp.MustCompile(`^[a-z0-9]{1,12}(,[a-z0-9]{1,12}){0,15}$`)
var invalid = errors.New("invalid or unbounded Telegram request")

func parse(raw string, history bool) (Source, error) {
	var s Source
	f := strings.Fields(raw)
	if len(f) == 0 {
		return s, invalid
	}
	m := link.FindStringSubmatch(f[0])
	if m == nil {
		return s, invalid
	}
	s.Peer = strings.ToLower(strings.TrimPrefix(m[1], "c/"))
	s.Mode = "id"
	if s.Peer == "joinchat" || s.Peer == "share" {
		return s, invalid
	}
	id, _ := strconv.Atoi(m[2])
	if id >= 2147483647 {
		return s, invalid
	}
	if history {
		if len(f) < 3 || len(f) > 4 || m[3] != "" {
			return s, invalid
		}
		s.Topic = id
		if strings.Contains(f[1], "-") {
			a, e := time.Parse(time.DateOnly, f[1])
			b, err := time.Parse(time.DateOnly, f[2])
			if e != nil || err != nil || b.Before(a) || b.Sub(a) > 30*24*time.Hour || b.After(time.Now()) || a.Unix() < 1 {
				return s, invalid
			}
			s.Mode = "time"
			s.First = int(a.Unix())
			s.Last = int(b.Unix()) + 86399
		} else {
			s.First, _ = strconv.Atoi(f[1])
			s.Last, _ = strconv.Atoi(f[2])
			if s.First < 1 || s.Last < s.First || s.Last >= 2147483647 || s.Last-s.First >= 10000 {
				return s, invalid
			}
		}
		if len(f) == 4 {
			s.Extensions = strings.ToLower(f[3])
			if !extensions.MatchString(s.Extensions) {
				return s, invalid
			}
		}
	} else {
		if len(f) != 1 || id == 0 {
			return s, invalid
		}
		if m[3] != "" {
			s.Topic = id
			id, _ = strconv.Atoi(m[3])
			if id >= 2147483647 {
				return s, invalid
			}
		}
		s.First = id
		s.Last = id
	}
	return s, nil
}

func (s Source) exportArgs(out string) []string {
	a, b := s.First, s.Last
	if s.Album {
		a = max(1, a-10)
		b = min(b+10, 2147483646)
	}
	args := []string{"chat", "export", "-c", s.Peer, "-T", s.Mode, "-i", fmt.Sprintf("%d,%d", a, b), "--raw", "-o", out}
	if s.Topic > 0 {
		args = append(args, "--topic", strconv.Itoa(s.Topic))
	}
	if s.Forward != nil {
		args = append(args, "--with-content")
	}
	return args
}
