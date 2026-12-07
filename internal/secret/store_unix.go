//go:build linux || darwin
// +build linux darwin

package secret

import (
	"fmt"
	"io"
	"io/ioutil"
	"os"
	"path/filepath"
	"sort"
	"sync/atomic"

	"golang.org/x/sys/unix"
)

// unixStore keeps an open directory descriptor for the lifetime of one
// operation and uses *at(2) syscalls. Opening the directory with
// O_NOFOLLOW and every record with O_NOFOLLOW closes the usual symlink
// swap / TOCTOU window: the kernel resolves the final component under
// the already-verified directory fd.
type unixStore struct {
	dir   string
	fd    int
	owner uint32
}

func openStore(dir string) (storeHandle, error) {
	if err := verifyAncestors(dir); err != nil {
		return nil, err
	}
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		if err == unix.ENOENT {
			return nil, ErrNotExist
		}
		return nil, fmt.Errorf("打开密钥目录 %s 失败: %v", dir, err)
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("读取密钥目录 %s 属性失败: %v", dir, err)
	}
	if statMode(&st)&unix.S_IFMT != unix.S_IFDIR {
		unix.Close(fd)
		return nil, fmt.Errorf("密钥目录 %s 不是目录", dir)
	}
	owner := statUID(&st)
	if err := checkDirPerm(os.FileMode(statMode(&st)&0777), owner, processEUID()); err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("密钥目录 %s 不安全: %v", dir, err)
	}
	return &unixStore{dir: dir, fd: fd, owner: owner}, nil
}

func processEUID() uint32 { return uint32(os.Geteuid()) }

// verifyAncestors applies an OpenSSH StrictModes-style check: every
// component from the store directory up to the filesystem root must be
// a real directory that is not group/world writable. A sticky
// world-writable directory such as /tmp is allowed because only the file
// owner can replace entries there.
func verifyAncestors(dir string) error {
	cur, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("解析密钥目录 %s 失败: %v", dir, err)
	}
	for {
		fi, err := os.Lstat(cur)
		if err != nil {
			if os.IsNotExist(err) {
				return ErrNotExist
			}
			return fmt.Errorf("检查路径组件 %s 失败: %v", cur, err)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("拒绝符号链接路径组件: %s", cur)
		}
		if !fi.IsDir() {
			return fmt.Errorf("路径组件不是目录: %s", cur)
		}
		perm := fi.Mode().Perm()
		if perm&0022 != 0 && fi.Mode()&os.ModeSticky == 0 {
			return fmt.Errorf("目录 %s 对组或其他用户可写（%04o），拒绝使用", cur, perm)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return nil
}

func (h *unixStore) close() error { return unix.Close(h.fd) }

// openFile opens a record under dirfd without following a final symlink.
func (h *unixStore) openFile(name string) (int, error) {
	fd, err := unix.Openat(h.fd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		switch err {
		case unix.ENOENT:
			return -1, ErrNotExist
		case unix.ELOOP:
			return -1, fmt.Errorf("拒绝符号链接: %s", name)
		case unix.EACCES:
			return -1, fmt.Errorf("密钥文件 %s 不可读（权限不足，期望 0600）", name)
		default:
			return -1, fmt.Errorf("打开密钥文件 %s 失败: %v", name, err)
		}
	}
	return fd, nil
}

func (h *unixStore) exists(name string) (bool, error) {
	fd, err := h.openFile(name)
	if err != nil {
		if err == ErrNotExist {
			return false, nil
		}
		return false, err
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return false, fmt.Errorf("读取密钥文件 %s 属性失败: %v", name, err)
	}
	if statMode(&st)&unix.S_IFMT != unix.S_IFREG {
		return false, fmt.Errorf("密钥路径 %s 不是普通文件", name)
	}
	return true, nil
}

func (h *unixStore) read(name string) ([]byte, error) {
	fd, err := h.openFile(name)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()

	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return nil, fmt.Errorf("读取密钥文件 %s 属性失败: %v", name, err)
	}
	regular := statMode(&st)&unix.S_IFMT == unix.S_IFREG
	if err := checkFilePerm(os.FileMode(statMode(&st)&0777), statUID(&st), processEUID(), statNlink(&st), regular); err != nil {
		return nil, fmt.Errorf("密钥文件 %s 不安全: %v", name, err)
	}
	data, err := ioutil.ReadAll(io.LimitReader(f, MaxSize+1))
	if err != nil {
		return nil, fmt.Errorf("读取密钥文件 %s 失败: %v", name, err)
	}
	if len(data) > MaxSize {
		return nil, fmt.Errorf("密钥文件 %s 超过上限 %d 字节", name, MaxSize)
	}
	return data, nil
}

var tmpSeq uint64

func (h *unixStore) write(name string, data []byte) error {
	tmp := fmt.Sprintf(".tmp-%s-%d-%d", name, os.Getpid(), atomic.AddUint64(&tmpSeq, 1))
	fd, err := h.createTemp(tmp)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), tmp)
	if _, err := f.Write(data); err != nil {
		f.Close()
		unix.Unlinkat(h.fd, tmp, 0)
		return fmt.Errorf("写入临时密钥文件失败: %v", err)
	}
	if err := unix.Fchmod(fd, 0600); err != nil {
		f.Close()
		unix.Unlinkat(h.fd, tmp, 0)
		return fmt.Errorf("设置临时密钥文件权限失败: %v", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		unix.Unlinkat(h.fd, tmp, 0)
		return fmt.Errorf("同步临时密钥文件失败: %v", err)
	}
	if err := f.Close(); err != nil {
		unix.Unlinkat(h.fd, tmp, 0)
		return fmt.Errorf("关闭临时密钥文件失败: %v", err)
	}
	if err := unix.Renameat(h.fd, tmp, h.fd, name); err != nil {
		unix.Unlinkat(h.fd, tmp, 0)
		return fmt.Errorf("原子替换密钥文件 %s 失败: %v", name, err)
	}
	if err := unix.Fsync(h.fd); err != nil {
		return fmt.Errorf("同步密钥目录失败: %v", err)
	}
	return nil
}

func (h *unixStore) createTemp(name string) (int, error) {
	var last error
	for i := 0; i < 5; i++ {
		fd, err := unix.Openat(h.fd, name,
			unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
		if err == nil {
			return fd, nil
		}
		if err != unix.EEXIST {
			return -1, fmt.Errorf("创建临时密钥文件失败: %v", err)
		}
		last = err
		name = fmt.Sprintf("%s-%d", name, atomic.AddUint64(&tmpSeq, 1))
	}
	return -1, fmt.Errorf("创建临时密钥文件失败: %v", last)
}

func (h *unixStore) remove(name string) error {
	fd, err := h.openFile(name)
	if err != nil {
		return err
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return fmt.Errorf("读取密钥文件 %s 属性失败: %v", name, err)
	}
	regular := statMode(&st)&unix.S_IFMT == unix.S_IFREG
	if err := checkFilePerm(os.FileMode(statMode(&st)&0777), statUID(&st), processEUID(), statNlink(&st), regular); err != nil {
		unix.Close(fd)
		return fmt.Errorf("密钥文件 %s 不安全: %v", name, err)
	}

	if err := unix.Unlinkat(h.fd, name, 0); err != nil {
		unix.Close(fd)
		if err == unix.ENOENT {
			return ErrNotExist
		}
		return fmt.Errorf("删除密钥文件 %s 失败: %v", name, err)
	}
	unix.Close(fd)
	if err := unix.Fsync(h.fd); err != nil {
		return fmt.Errorf("同步密钥目录失败: %v", err)
	}
	return nil
}

// lock takes an advisory exclusive lock on the store directory for a
// compound read-modify-write operation (marker init, record add, migrate,
// rekey). Reads stay lock-free because rename is atomic.
func (h *unixStore) lock() { _ = unix.Flock(h.fd, unix.LOCK_EX) }

func (h *unixStore) unlock() { _ = unix.Flock(h.fd, unix.LOCK_UN) }

func (h *unixStore) list() ([]string, error) {
	fd, err := unix.Openat(h.fd, ".",
		unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("打开密钥目录 %s 失败: %v", h.dir, err)
	}
	f := os.NewFile(uintptr(fd), h.dir)
	defer f.Close()
	names, err := f.Readdirnames(-1)
	if err != nil {
		return nil, fmt.Errorf("列出密钥目录 %s 失败: %v", h.dir, err)
	}
	sort.Strings(names)
	return names, nil
}
