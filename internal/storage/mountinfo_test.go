package storage

import (
	"strings"
	"testing"
)

func TestParseMountInfo(t *testing.T) {
	document := "36 35 98:0 /mnt1 /mnt/my\\040disk rw,noatime master:1 - ext4 /dev/mapper/veracrypt1 rw,errors=continue\n" +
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
		entry.FSType != "ext4" || entry.Source != "/dev/mapper/veracrypt1" {
		t.Fatalf("unexpected entry: %+v", entry)
	}
	if entries[1].ReadWrite {
		t.Fatal("read-only mount accepted as writable")
	}
	found, err := findMount(entries, "/mnt/my disk")
	if err != nil || found.ID != 36 {
		t.Fatalf("find: %+v err=%v", found, err)
	}
	if _, err := findMount(entries, "/mnt/missing"); err == nil {
		t.Fatal("missing mount accepted")
	}
}

func TestMountInfoRejectsAmbiguity(t *testing.T) {
	line := "36 35 98:0 / /mnt/media rw - ext4 /dev/sda1 rw"
	entries, err := parseMountInfo([]byte(line + "\n" + line + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := findMount(entries, "/mnt/media"); err == nil {
		t.Fatal("overmounted path accepted")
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
