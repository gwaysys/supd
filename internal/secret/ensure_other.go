//go:build !linux && !darwin
// +build !linux,!darwin

package secret

import (
	"fmt"
	"os"
)

// EnsureDir is the non-unix fallback: it cannot change ownership, so the
// caller must run as the account that should own the store.
func EnsureDir(dir, owner string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("创建密钥目录 %s 失败: %v", dir, err)
	}
	return os.Chmod(dir, 0700)
}
