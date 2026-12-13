//go:build !linux

package vault

import "context"

func startLoginProcess(context.Context, Config, LoginMode) (loginProcess, error) {
	return nil, ErrUnsupportedPlatform
}
