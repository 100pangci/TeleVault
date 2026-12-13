package storage

import (
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
)

func TestExampleConfig(t *testing.T) {
	filename := filepath.Join("..", "..", "storage-agent", "config.example.toml")
	config, err := LoadConfig(filename)
	if err != nil {
		t.Fatalf("load example: %v", err)
	}
	if config.Staging != "/srv/televault/staging" {
		t.Fatalf("unexpected staging: %s", config.Staging)
	}
	if config.StateDir != "/srv/televault/.televault-agent" {
		t.Fatalf("unexpected default state directory: %s", config.StateDir)
	}
	if config.VeraCryptBin != "/usr/bin/veracrypt" {
		t.Fatalf("unexpected default VeraCrypt binary: %s", config.VeraCryptBin)
	}
	if len(config.Backends) != 1 {
		t.Fatalf("unexpected backends: %d", len(config.Backends))
	}
	backend := config.Backends[0]
	if backend.ID != "media" || backend.Kind != KindVeraCrypt ||
		backend.NumberGroup != 1 || backend.Subdirectory != "Telegram" ||
		backend.MountPoint != "/mnt/media" {
		t.Fatalf("unexpected backend: %+v", backend)
	}
	number, matched, err := volumeNumber("volume7.hc", backend.pattern(), backend.NumberGroup)
	if err != nil || !matched || number != 7 {
		t.Fatalf("example pattern: number=%d matched=%v err=%v", number, matched, err)
	}
}

func TestConfigOptionsAndLocalBackend(t *testing.T) {
	config, err := ParseConfig([]byte(`
staging = "/srv/staging"
state_dir = "/srv/state" # durable receipts
veracrypt_bin = "/usr/local/bin/veracrypt"
[[backends]]
id = "local"
kind = "local"
mount_point = "/srv/destination"
subdirectory = "Telegram/Nested"
reserve_bytes = 1048576
`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if config.StateDir != "/srv/state" || config.Backends[0].ReserveBytes != 1<<20 {
		t.Fatalf("optional values ignored: %+v", config)
	}
	if config.VeraCryptBin != "/usr/local/bin/veracrypt" {
		t.Fatalf("veracrypt_bin ignored: %s", config.VeraCryptBin)
	}
	if got := path.Join(config.Backends[0].MountPoint, config.Backends[0].Subdirectory); got != "/srv/destination/Telegram/Nested" {
		t.Fatalf("unexpected destination: %s", got)
	}
}

func TestConfigRejectsUnsafePolicy(t *testing.T) {
	base := `
staging = "/srv/staging"
[[backends]]
id = "media"
kind = "veracrypt"
scan_dir = "/srv/volumes"
pattern = '^volume([0-9]+)\.hc$'
number_group = 1
mount_point = "/mnt/media"
subdirectory = "Telegram"
`
	cases := map[string]string{
		"relative staging":  strings.Replace(base, `staging = "/srv/staging"`, `staging = "staging"`, 1),
		"root staging":      strings.Replace(base, `staging = "/srv/staging"`, `staging = "/"`, 1),
		"unknown key":       strings.Replace(base, "staging = ", "unknown = 1\nstaging = ", 1),
		"unsafe subdir":     strings.Replace(base, `subdirectory = "Telegram"`, `subdirectory = "../Telegram"`, 1),
		"absolute subdir":   strings.Replace(base, `subdirectory = "Telegram"`, `subdirectory = "/Telegram"`, 1),
		"backslash subdir":  strings.Replace(base, `subdirectory = "Telegram"`, `subdirectory = "Tele\\gram"`, 1),
		"bad pattern":       strings.Replace(base, `'^volume([0-9]+)\.hc$'`, `'['`, 1),
		"missing group":     strings.Replace(base, "number_group = 1", "number_group = 2", 1),
		"zero group":        strings.Replace(base, "number_group = 1", "number_group = 0", 1),
		"missing scan":      strings.Replace(base, `scan_dir = "/srv/volumes"`, ``, 1),
		"overlap":           strings.Replace(base, `mount_point = "/mnt/media"`, `mount_point = "/srv/staging/mnt"`, 1),
		"state in staging":  strings.Replace(base, "staging = \"/srv/staging\"", "staging = \"/srv/staging\"\nstate_dir = \"/srv/staging/state\"", 1),
		"negative reserve":  strings.Replace(base, `subdirectory = "Telegram"`, `subdirectory = "Telegram"`+"\nreserve_bytes = -1", 1),
		"duplicate backend": base + strings.Replace(base[strings.Index(base, "[[backends]]"):], `id = "media"`, `id = "media"`, 1),
		"local scan fields": strings.Replace(base, `kind = "veracrypt"`, `kind = "local"`, 1),
		"unsupported kind":  strings.Replace(base, `kind = "veracrypt"`, `kind = "s3"`, 1),
	}
	for name, document := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseConfig([]byte(document)); err == nil {
				t.Fatal("unsafe configuration accepted")
			}
		})
	}
	if _, err := ParseConfig([]byte("staging = \"/srv/staging\"\n[[backends]]\n")); err == nil {
		t.Fatal("empty backend accepted")
	}
}

func TestTOMLStrictness(t *testing.T) {
	base := `
staging = "/srv/staging"
state_dir = "/srv/state"
[[backends]]
id = "local"
kind = "local"
mount_point = "/srv/destination"
subdirectory = "Telegram"
`
	if _, err := ParseConfig([]byte(`
staging = "/srv/st#aging" # a hash inside a string
state_dir = "/srv/state"
[[backends]]
id = "local"
kind = "local"
mount_point = "/srv/destination"
subdirectory = "Telegram"
`)); err != nil {
		t.Fatalf("valid TOML rejected: %v", err)
	}
	for name, document := range map[string]string{
		"unknown top key":      strings.Replace(base, "staging = ", "unknown = 1\nstaging = ", 1),
		"unknown backend key":  strings.Replace(base, `subdirectory = "Telegram"`, "subdirectory = \"Telegram\"\nextra = true", 1),
		"unsupported table":    base + "[table]\nkey = 1\n",
		"unterminated string":  strings.Replace(base, `staging = "/srv/staging"`, `staging = "/srv/staging`, 1),
		"duplicate key":        strings.Replace(base, "staging = ", "staging = \"/srv/other\"\nstaging = ", 1),
		"invalid backend type": strings.Replace(base, `id = "local"`, `id = ["local"]`, 1),
		"control character":    strings.Replace(base, `id = "local"`, `id = "line\nfeed"`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseConfig([]byte(document)); err == nil {
				t.Fatal("invalid TOML accepted")
			}
		})
	}
}

func TestLoadConfigRejectsNonRegular(t *testing.T) {
	if _, err := LoadConfig(t.TempDir()); err == nil {
		t.Fatal("directory accepted as config")
	}
	if _, err := LoadConfig(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("missing config accepted")
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("staging = \"/srv/staging\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(path); err == nil {
		t.Fatal("configuration without backends accepted")
	}
}
