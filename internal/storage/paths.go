package storage

import "path/filepath"

func canonicalPath(value string) string {
	resolved, err := filepath.EvalSymlinks(value)
	if err != nil {
		return filepath.Clean(value)
	}
	return resolved
}

func samePath(left, right string) bool {
	if left == "" || right == "" {
		return false
	}
	return canonicalPath(left) == canonicalPath(right)
}
