package storage

import (
	"errors"
	"regexp"
	"strconv"
)

// volumeNumber performs a full match and extracts the configured capture
// group. A name that does not match is ignored; a matching name with an
// ambiguous or malformed number is a configuration hazard.
func volumeNumber(name string, expression *regexp.Regexp, group int) (int, bool, error) {
	if expression == nil || group < 1 || group > expression.NumSubexp() {
		return 0, false, errors.New("invalid volume pattern")
	}
	indices := expression.FindStringSubmatchIndex(name)
	if indices == nil {
		return 0, false, nil
	}
	if indices[0] != 0 || indices[1] != len(name) {
		return 0, false, nil
	}
	start := indices[group*2]
	end := indices[group*2+1]
	if start < 0 || end < 0 {
		return 0, true, errors.New("missing volume number")
	}
	digits := name[start:end]
	if len(digits) < 1 || len(digits) > 18 {
		return 0, true, errors.New("invalid volume number")
	}
	for _, character := range digits {
		if character < '0' || character > '9' {
			return 0, true, errors.New("invalid volume number")
		}
	}
	number, err := strconv.ParseInt(digits, 10, 64)
	if err != nil || number < 0 || number > int64(^uint(0)>>1) {
		return 0, true, errors.New("invalid volume number")
	}
	return int(number), true, nil
}
