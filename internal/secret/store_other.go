//go:build !linux && !darwin
// +build !linux,!darwin

package secret

import (
	"fmt"
	"io/ioutil"
	"os"
	"path/filepath"
	"sort"
)

// osStore is the portable fallback for platforms without openat(2).
// It keeps the same atomic-write and symlink-rejection policy, but the
// TOCTOU window between Lstat and Open is wider than on unix; the unix
// backend is the supported production path.
type osStore struct {
	dir string
}

func openStore(dir string) (storeHandle, error) {
	fi, err := os.Lstat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrNotExist
		}
		return nil, fmt.Errorf("检查密钥目录 %s 失败: %v", dir, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("拒绝符号链接路径组件: %s", dir)
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("密钥目录 %s 不是目录", dir)
	}
	return &osStore{dir: dir}, nil
}

func (h *osStore) path(name string) string { return filepath.Join(h.dir, name) }

func (h *osStore) lstat(name string) (os.FileInfo, error) {
	fi, err := os.Lstat(h.path(name))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrNotExist
		}
		return nil, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("拒绝符号链接: %s", name)
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("密钥路径 %s 不是普通文件", name)
	}
	return fi, nil
}

func (h *osStore) exists(name string) (bool, error) {
	_, err := h.lstat(name)
	if err == ErrNotExist {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (h *osStore) read(name string) ([]byte, error) {
	fi, err := h.lstat(name)
	if err != nil {
		return nil, err
	}
	if fi.Size() > MaxSize {
		return nil, fmt.Errorf("密钥文件 %s 超过上限 %d 字节", name, MaxSize)
	}
	return ioutil.ReadFile(h.path(name))
}

func (h *osStore) write(name string, data []byte) error {
	tmp, err := ioutil.TempFile(h.dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("创建临时密钥文件失败: %v", err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		tmp.Close()
		os.Remove(tmpName)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("写入临时密钥文件失败: %v", err)
	}
	if err := tmp.Chmod(0600); err != nil {
		cleanup()
		return fmt.Errorf("设置临时密钥文件权限失败: %v", err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("同步临时密钥文件失败: %v", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("关闭临时密钥文件失败: %v", err)
	}
	if err := os.Rename(tmpName, h.path(name)); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("原子替换密钥文件 %s 失败: %v", name, err)
	}
	return syncDir(h.dir)
}

func (h *osStore) remove(name string) error {
	if _, err := h.lstat(name); err != nil {
		return err
	}
	if err := os.Remove(h.path(name)); err != nil {
		if os.IsNotExist(err) {
			return ErrNotExist
		}
		return fmt.Errorf("删除密钥文件 %s 失败: %v", name, err)
	}
	return syncDir(h.dir)
}

func (h *osStore) close() error { return nil }

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func (h *osStore) lock() {}

func (h *osStore) unlock() {}

func (h *osStore) list() ([]string, error) {
	f, err := os.Open(h.dir)
	if err != nil {
		return nil, fmt.Errorf("打开密钥目录 %s 失败: %v", h.dir, err)
	}
	defer f.Close()
	names, err := f.Readdirnames(-1)
	if err != nil {
		return nil, fmt.Errorf("列出密钥目录 %s 失败: %v", h.dir, err)
	}
	sort.Strings(names)
	return names, nil
}
