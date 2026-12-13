package storage

import (
	"path"
	"strconv"
	"strings"
)

type veraCryptMount struct {
	Slot       int
	Volume     string
	Device     string
	MountPoint string
}

// parseVeraCryptList parses the non-verbose output of "veracrypt -t --list":
//
//	SlotNumber: QuoteSpaces(volume.Path) VirtualDevice QuoteSpaces(volume.MountPoint)
//
// The path, virtual device and mount point are correlated on the same line;
// matching unrelated fields across different volumes is not valid evidence.
func parseVeraCryptList(output []byte) []veraCryptMount {
	var mounts []veraCryptMount
	for _, line := range strings.Split(strings.ReplaceAll(string(output), "\r\n", "\n"), "\n") {
		fields, ok := splitQuotedFields(strings.TrimSpace(line))
		if !ok || len(fields) != 4 {
			continue
		}
		slotText, present := strings.CutSuffix(fields[0], ":")
		if !present {
			continue
		}
		slot, err := strconv.Atoi(slotText)
		if err != nil || slot < 0 {
			continue
		}
		if !path.IsAbs(fields[1]) || fields[2] == "" || !path.IsAbs(fields[3]) {
			continue
		}
		mounts = append(mounts, veraCryptMount{
			Slot:       slot,
			Volume:     fields[1],
			Device:     fields[2],
			MountPoint: fields[3],
		})
	}
	return mounts
}

// splitQuotedFields handles VeraCrypt's QuoteSpaces convention. Quotes group
// spaces; backslash escapes are accepted inside quotes.
func splitQuotedFields(line string) ([]string, bool) {
	var fields []string
	var builder strings.Builder
	quoted := false
	escaped := false
	started := false
	flush := func() {
		if started {
			fields = append(fields, builder.String())
			builder.Reset()
			started = false
		}
	}
	for index := 0; index < len(line); index++ {
		character := line[index]
		if quoted {
			switch {
			case escaped:
				builder.WriteByte(character)
				escaped = false
				started = true
			case character == '\\':
				escaped = true
				started = true
			case character == '"':
				quoted = false
				started = true
			default:
				builder.WriteByte(character)
				started = true
			}
			continue
		}
		switch character {
		case ' ', '\t':
			flush()
		case '"':
			quoted = true
			started = true
		default:
			builder.WriteByte(character)
			started = true
		}
	}
	if quoted || escaped {
		return nil, false
	}
	flush()
	return fields, true
}

func sameDevice(device, mountSource string) bool {
	device = strings.TrimSpace(device)
	mountSource = strings.TrimSpace(mountSource)
	if device == "" || mountSource == "" {
		return false
	}
	if strings.EqualFold(device, mountSource) {
		return true
	}
	if path.IsAbs(device) && path.IsAbs(mountSource) {
		return samePath(device, mountSource)
	}
	return false
}
