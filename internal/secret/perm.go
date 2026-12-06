package secret

import (
	"fmt"
	"os"
)

// checkDirPerm is the policy for a store directory: exactly 0700 and
// owned by the effective user. root (euid 0) is the trusted system
// administrator and may operate a store owned by a service account, the
// same way root can read a user's Keychain/DPAPI files.
func checkDirPerm(perm os.FileMode, owner, euid uint32) error {
	if perm.Perm() != 0700 {
		return fmt.Errorf("目录权限必须为 0700，当前为 %04o", perm.Perm())
	}
	if euid != 0 && owner != euid {
		return fmt.Errorf("目录属主 uid=%d 与当前用户 uid=%d 不符", owner, euid)
	}
	return nil
}

// checkFilePerm is the policy for a record: a regular file with exactly
// 0600, a single hard link, and owned by the effective user (root is
// trusted). Nlink==1 rejects a hard link planted by another user.
func checkFilePerm(perm os.FileMode, owner, euid uint32, nlink uint64, regular bool) error {
	if !regular {
		return fmt.Errorf("不是普通文件")
	}
	if perm.Perm() != 0600 {
		return fmt.Errorf("文件权限必须为 0600，当前为 %04o", perm.Perm())
	}
	if euid != 0 && owner != euid {
		return fmt.Errorf("文件属主 uid=%d 与当前用户 uid=%d 不符", owner, euid)
	}
	if nlink != 1 {
		return fmt.Errorf("文件硬链接数必须为 1，当前为 %d", nlink)
	}
	return nil
}
