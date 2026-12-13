package storage

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestValidateTargets(t *testing.T) {
	direct := func(path string) Target {
		return Target{Name: "media", Path: path, Strategy: StrategyDirect}
	}
	mount := func(strategy, path, device, fs string) Target {
		return Target{Name: "media", Path: path, Strategy: strategy, Device: device, FSType: fs, MinFree: 1024}
	}

	for _, target := range []Target{
		direct(ArchiveRoot),
		direct(ArchiveRoot + "/media"),
		direct(ArchiveRoot + "/a/b"),
		mount(StrategyMountAuto, ArchiveRoot+"/media", "8:1", "ext4"),
		mount(StrategyMountConfirm, ArchiveRoot+"/a/b", "259:2", "xfs"),
	} {
		if err := Validate(target); err != nil {
			t.Fatalf("valid target rejected: %+v: %v", target, err)
		}
	}

	for name, target := range map[string]Target{
		"relative path":       direct("archive/media"),
		"root path":           direct("/"),
		"outside archive":     direct("/srv/media"),
		"prefix trick":        direct("/archive2/media"),
		"parent traversal":    direct("/archive/../etc"),
		"dot segment":         direct("/archive/./media"),
		"empty segment":       direct("/archive//media"),
		"trailing slash":      direct("/archive/media/"),
		"control character":   direct("/archive/me\x01dia"),
		"backslash":           direct("/archive/me\\dia"),
		"bad name":            {Name: "a b", Path: ArchiveRoot, Strategy: StrategyDirect},
		"empty name":          {Name: "", Path: ArchiveRoot, Strategy: StrategyDirect},
		"bad strategy":        {Name: "media", Path: ArchiveRoot, Strategy: "local"},
		"negative minfree":    {Name: "media", Path: ArchiveRoot, Strategy: StrategyDirect, MinFree: -1},
		"mount at archive":    mount(StrategyMountAuto, ArchiveRoot, "8:1", "ext4"),
		"mount outside":       mount(StrategyMountAuto, "/mnt/media", "8:1", "ext4"),
		"mount missing dev":   mount(StrategyMountConfirm, ArchiveRoot+"/media", "", "ext4"),
		"mount missing fs":    mount(StrategyMountConfirm, ArchiveRoot+"/media", "8:1", ""),
		"mount bad dev":       mount(StrategyMountAuto, ArchiveRoot+"/media", "8", "ext4"),
		"mount bad dev 2":     mount(StrategyMountAuto, ArchiveRoot+"/media", "a:1", "ext4"),
		"mount extra dev":     mount(StrategyMountAuto, ArchiveRoot+"/media", "1:2:3", "ext4"),
		"mount huge dev":      mount(StrategyMountAuto, ArchiveRoot+"/media", "4294967296:1", "ext4"),
		"mount bad fs type":   mount(StrategyMountAuto, ArchiveRoot+"/media", "8:1", "ext 4"),
		"mount empty fs type": mount(StrategyMountAuto, ArchiveRoot+"/media", "8:1", ""),
	} {
		t.Run(name, func(t *testing.T) {
			if err := Validate(target); err == nil {
				t.Fatalf("unsafe target accepted: %+v", target)
			}
		})
	}
}

func TestJSONFieldNamesAreUppercase(t *testing.T) {
	status, err := json.Marshal(Status{
		Identity: "opaque-digest",
		Ready:    true,
		Free:     1,
		Total:    2,
		Device:   "8:1",
		FSType:   "ext4",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"Identity"`, `"Ready"`, `"Free"`, `"Total"`, `"Device"`, `"FSType"`} {
		if !strings.Contains(string(status), field) {
			t.Fatalf("status JSON is missing %s: %s", field, status)
		}
	}
	if strings.Contains(string(status), `"identity"`) || strings.Contains(string(status), `"ready"`) {
		t.Fatalf("status JSON used lowercase field names: %s", status)
	}

	target, err := json.Marshal(Target{Name: "media", Path: ArchiveRoot, Strategy: StrategyDirect})
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"Name"`, `"Path"`, `"Strategy"`, `"Device"`, `"FSType"`, `"MinFree"`} {
		if !strings.Contains(string(target), field) {
			t.Fatalf("target JSON is missing %s: %s", field, target)
		}
	}
}
