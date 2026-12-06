//go:build linux || darwin
// +build linux darwin

package secret

import (
	"fmt"
	"os"
	"os/user"
	"strconv"
)

// EnsureDir creates the store directory with exactly 0700 and, when
// owner is non-empty, hands it to that account (SUP_USER / install user).
// The result is re-opened and validated, so a pre-existing symlink or a
// permission that could not be applied fails loudly.
func EnsureDir(dir, owner string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("创建密钥目录 %s 失败: %v", dir, err)
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return fmt.Errorf("设置密钥目录 %s 权限失败: %v", dir, err)
	}
	if owner != "" {
		u, err := user.Lookup(owner)
		if err != nil {
			return fmt.Errorf("解析安装用户 %q 失败: %v", owner, err)
		}
		uid, err := strconv.Atoi(u.Uid)
		if err != nil {
			return fmt.Errorf("解析用户 %q 的 uid 失败: %v", owner, err)
		}
		gid, err := strconv.Atoi(u.Gid)
		if err != nil {
			return fmt.Errorf("解析用户 %q 的 gid 失败: %v", owner, err)
		}
		if err := os.Chown(dir, uid, gid); err != nil {
			return fmt.Errorf("设置密钥目录 %s 属主失败: %v", dir, err)
		}
	}
	h, err := openStore(dir)
	if err != nil {
		return fmt.Errorf("校验密钥目录 %s 失败: %v", dir, err)
	}
	return h.close()
}
