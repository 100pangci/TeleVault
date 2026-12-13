package storage

import (
	"strings"
	"testing"
)

func TestParseMountInfo(t *testing.T) {
	document := "36 35 98:0 /mnt1 /mnt/my\\040disk rw,noatime master:1 - ext4 /dev/sda1 rw,errors=continue\n" +
		"37 35 0:42 / /run/user/1000 ro,nosuid - tmpfs tmpfs rw,size=1024k\n"
	entries, err := parseMountInfo([]byte(document))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries=%d", len(entries))
	}
	entry := entries[0]
	if entry.ID != 36 || entry.ParentID != 35 || entry.Major != 98 || entry.Minor != 0 ||
		entry.MountPoint != "/mnt/my disk" || !entry.ReadWrite ||
		entry.FSType != "ext4" || entry.Source != "/dev/sda1" {
		t.Fatalf("unexpected entry: %+v", entry)
	}
	if entries[1].ReadWrite {
		t.Fatal("read-only mount accepted as writable")
	}
	found, err := findMount(entries, "/mnt/my disk", 0, false)
	if err != nil || found.ID != 36 {
		t.Fatalf("find: %+v err=%v", found, err)
	}
	if _, err := findMount(entries, "/mnt/missing", 0, false); err == nil {
		t.Fatal("missing mount accepted")
	}
}

func TestFindMountUsesIdentity(t *testing.T) {
	entries := []mountEntry{
		{ID: 10, MountPoint: "/archive/media"},
		{ID: 11, MountPoint: "/archive/media"},
	}
	if _, err := findMount(entries, "/archive/media", 0, false); err == nil {
		t.Fatal("ambiguous mount accepted without an identity")
	}
	found, err := findMount(entries, "/archive/media", 11, true)
	if err != nil || found.ID != 11 {
		t.Fatalf("identity did not select the mount: %+v err=%v", found, err)
	}
	if _, err := findMount(entries, "/archive/media", 12, true); err == nil {
		t.Fatal("unknown mount identity accepted")
	}
}

func TestCoveringMount(t *testing.T) {
	entries := []mountEntry{
		{ID: 1, MountPoint: "/"},
		{ID: 2, MountPoint: "/archive"},
		{ID: 3, MountPoint: "/archive/media"},
	}
	found, err := coveringMount(entries, "/archive/media/telegram", 0, false)
	if err != nil || found.ID != 3 {
		t.Fatalf("longest mount not selected: %+v err=%v", found, err)
	}
	found, err = coveringMount(entries, "/archive/other", 0, false)
	if err != nil || found.ID != 2 {
		t.Fatalf("archive mount not selected: %+v err=%v", found, err)
	}
	found, err = coveringMount(entries, "/elsewhere", 0, false)
	if err != nil || found.ID != 1 {
		t.Fatalf("root mount not selected: %+v err=%v", found, err)
	}
	if coversMount("/archive", "/archive2/file") {
		t.Fatal("prefix without a path boundary was treated as a mount ancestor")
	}
	if _, err := coveringMount(entries, "/archive/media", 9, true); err == nil {
		t.Fatal("unknown mount identity accepted")
	}
	found, err = coveringMount(entries, "/archive/media", 2, true)
	if err != nil || found.ID != 2 {
		t.Fatalf("authoritative mount identity ignored: %+v err=%v", found, err)
	}
}

func TestMountInfoRejectsMalformed(t *testing.T) {
	for _, document := range []string{
		"",
		"1 2 3:4 / / rw",
		"x 2 3:4 / / rw - ext4 source rw",
		"0 2 3:4 / / rw - ext4 source rw",
		"1 2 nope / / rw - ext4 source rw",
		"1 2 3:4 / relative rw - ext4 source rw",
		"1 2 3:4 / / rw ext4 source rw",
		"1 2 3:4 / / rw - ext4 source",
		"1 2 3:4 / / rw - ext4 source\\999 rw",
	} {
		if _, err := parseMountInfo([]byte(document)); err == nil {
			t.Fatalf("accepted %q", document)
		}
	}
}

func TestMountFieldUnescape(t *testing.T) {
	for input, expected := range map[string]string{
		`/a b`:    "/a b",
		`/a\040b`: "/a b",
		`/a\134b`: `/a\b`,
		`/a\011b`: "/a\tb",
		`/simple`: "/simple",
	} {
		value, err := unescapeMountField(input)
		if err != nil || value != expected {
			t.Fatalf("%q -> %q err=%v", input, value, err)
		}
	}
	if _, err := unescapeMountField(`/bad\04`); err == nil {
		t.Fatal("truncated escape accepted")
	}
	if _, err := unescapeMountField(`/bad\999`); err == nil {
		t.Fatal("invalid escape accepted")
	}
}

func TestMountInfoSourceEscapes(t *testing.T) {
	document := "1 1 8:1 / /mnt/a\\040b rw - ext4 /dev/sda\\0401 rw\n"
	entries, err := parseMountInfo([]byte(document))
	if err != nil {
		t.Fatal(err)
	}
	if entries[0].Source != "/dev/sda 1" {
		t.Fatalf("source=%q", entries[0].Source)
	}
	if !strings.Contains(entries[0].SuperOpts, "rw") {
		t.Fatalf("super options=%q", entries[0].SuperOpts)
	}
}
