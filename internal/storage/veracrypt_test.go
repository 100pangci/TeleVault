package storage

import "testing"

func TestParseVeraCryptList(t *testing.T) {
	output := []byte("1: /srv/volumes/volume7.hc /dev/mapper/veracrypt1 /mnt/media\n" +
		"2: \"/srv/volumes/with space.hc\" /dev/loop8 \"/mnt/my media\"\n" +
		"3: relative/path /dev/loop9 /mnt/ignored\n" +
		"not a slot line\n")
	mounts := parseVeraCryptList(output)
	if len(mounts) != 2 {
		t.Fatalf("mounts=%+v", mounts)
	}
	if mounts[0].Slot != 1 || mounts[0].Volume != "/srv/volumes/volume7.hc" ||
		mounts[0].Device != "/dev/mapper/veracrypt1" || mounts[0].MountPoint != "/mnt/media" {
		t.Fatalf("first mount=%+v", mounts[0])
	}
	if mounts[1].Slot != 2 || mounts[1].Volume != "/srv/volumes/with space.hc" ||
		mounts[1].Device != "/dev/loop8" || mounts[1].MountPoint != "/mnt/my media" {
		t.Fatalf("second mount=%+v", mounts[1])
	}
	if fields, ok := splitQuotedFields(`1: "unterminated /dev/loop0 /mnt`); ok || fields != nil {
		t.Fatalf("unterminated quote accepted: %v", fields)
	}
}

func TestSameDevice(t *testing.T) {
	if !sameDevice("veracrypt", "veracrypt") || !sameDevice("/dev/loop7", "/dev/loop7") {
		t.Fatal("identical device rejected")
	}
	if sameDevice("/dev/loop7", "/dev/loop8") || sameDevice("veracrypt", "/dev/loop7") {
		t.Fatal("different device accepted")
	}
}
