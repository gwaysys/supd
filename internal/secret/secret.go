// Package secret implements supd's built-in credential store.
//
// The design follows the security model of the OS credential vaults
// (Linux Secret Service / GNOME Keyring, Windows DPAPI + Credential
// Manager, macOS Keychain): one store belongs to exactly one OS user,
// the directory is 0700 and every record is 0600, and the kernel UID /
// file-permission boundary is what isolates users from each other.
//
// Unlike DPAPI/Keychain the default store does NOT encrypt records at
// rest: the only protection is the filesystem permission bits. An
// optional password layer (encrypted-v1) wraps a random DEK with a
// PBKDF2-derived KEK and encrypts each record with AES-256-GCM. See
// README "Secret store".
package secret

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	// DefaultDir is the system-wide store consumed by the supd service
	// account. It is created 0700 by `supd setup install`.
	DefaultDir = "/var/supd/secret"
	// EnvDir overrides the store location (tests, packaging, per-user
	// service accounts that must not share the system store).
	EnvDir = "SUPD_SECRET_DIR"
	// MaxSize caps a single secret. Credentials are small; the cap keeps
	// a runaway pipe from filling the disk.
	MaxSize = 1 << 20
	// metaSuffix is appended to a key to form its metadata file name.
	metaSuffix = ".meta"
)

var (
	// ErrExists is returned by Add when the key exists and force is false.
	ErrExists = errors.New("密钥已存在（如需覆盖请使用 --force）")
	// ErrNotExist is returned when the key or the store directory is absent.
	ErrNotExist = errors.New("密钥不存在")
	// ErrEmpty is returned when the supplied secret has no content.
	ErrEmpty = errors.New("密钥内容为空，已拒绝写入")
)

// ResolveDir applies the flag > environment > default precedence and
// returns an absolute path so log messages and file operations agree.
func ResolveDir(flagDir string) string {
	dir := DefaultDir
	if flagDir != "" {
		dir = flagDir
	} else if v := os.Getenv(EnvDir); v != "" {
		dir = v
	}
	if abs, err := filepath.Abs(dir); err == nil {
		return abs
	}
	return filepath.Clean(dir)
}

// ValidateKey enforces the key whitelist. Keys are file names, so the
// whitelist is deliberately strict: no separators, no whitespace, no
// "."/".." components, and no ".meta" suffix (which would collide with
// the metadata file of another key).
func ValidateKey(key string) error {
	if key == "" {
		return fmt.Errorf("密钥名不能为空")
	}
	if len(key) > 64 {
		return fmt.Errorf("密钥名过长（最多 64 字节）")
	}
	if key == "." || key == ".." {
		return fmt.Errorf("非法密钥名: %q", key)
	}
	if strings.HasSuffix(key, metaSuffix) {
		return fmt.Errorf("密钥名不能以 %q 结尾（与元数据文件冲突）", metaSuffix)
	}
	if strings.HasPrefix(key, ".supd") || strings.HasPrefix(key, ".tmp-") {
		return fmt.Errorf("密钥名不能使用保留前缀 .supd / .tmp-")
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		ok := (c >= 'a' && c <= 'z') ||
			(c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') ||
			c == '.' || c == '_' || c == '-'
		if !ok {
			return fmt.Errorf("密钥名只允许 [A-Za-z0-9._-]，非法字符位于第 %d 字节", i+1)
		}
	}
	return nil
}

// Meta is the optional sidecar record. It never contains the secret.
type Meta struct {
	Schema    int    `json:"schema"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
	Version   int    `json:"version"`
}

// Store is a credential store rooted at Dir.
type Store struct {
	Dir string
}

// New returns a Store resolved through ResolveDir.
func New(dir string) *Store {
	return &Store{Dir: ResolveDir(dir)}
}

// Path returns the absolute data-file path for key.
func (s *Store) Path(key string) string {
	return filepath.Join(s.Dir, key)
}

// MetaPath returns the metadata-file path for key.
func (s *Store) MetaPath(key string) string {
	return filepath.Join(s.Dir, key+metaSuffix)
}

// Add stores data under key. It refuses an existing key unless force is
// true. The secret file is written atomically (temp + fsync + rename +
// directory fsync) with mode 0600. Metadata is best-effort and contains
// no plaintext.
func (s *Store) Add(key string, data []byte, force bool) (path string, created bool, err error) {
	if err := ValidateKey(key); err != nil {
		return "", false, err
	}
	if IsEmptyValue(data) {
		return "", false, ErrEmpty
	}
	if len(data) > MaxSize {
		return "", false, fmt.Errorf("密钥内容超过上限 %d 字节", MaxSize)
	}

	h, err := openStore(s.Dir)
	if err != nil {
		return "", false, describeStoreError(s.Dir, err)
	}
	defer h.close()
	h.lock()
	defer h.unlock()

	// Plaintext writes are forbidden once a store is encrypted.
	if _, err := readMarker(h); err == nil {
		return "", false, ErrStoreEncrypted
	} else if err != ErrNotEncrypted {
		return "", false, err
	}

	exists, err := h.exists(key)
	if err != nil {
		return "", false, err
	}
	if exists && !force {
		return "", false, ErrExists
	}
	if err := h.write(key, data); err != nil {
		return "", false, err
	}
	bumpMeta(h, key)
	return filepath.Join(s.Dir, key), !exists, nil
}

// Get returns the exact bytes stored for key after validating the store
// directory and the file ownership/permissions.
func (s *Store) Get(key string) ([]byte, error) {
	if err := ValidateKey(key); err != nil {
		return nil, err
	}
	h, err := openStore(s.Dir)
	if err != nil {
		return nil, describeStoreError(s.Dir, err)
	}
	defer h.close()
	if _, err := readMarker(h); err == nil {
		return nil, ErrStoreEncrypted
	} else if err != ErrNotEncrypted {
		return nil, err
	}
	data, err := h.read(key)
	if err != nil {
		return nil, err
	}
	if isEncryptedRecord(data) {
		ZeroBytes(data)
		return nil, ErrMarkerMissing
	}
	return data, nil
}

// Exists reports whether key has a data file, applying the same path
// safety checks as Get (but not the file permission policy, so a damaged
// file can still be observed/removed with force where appropriate).
func (s *Store) Exists(key string) (bool, error) {
	if err := ValidateKey(key); err != nil {
		return false, err
	}
	h, err := openStore(s.Dir)
	if err != nil {
		if err == ErrNotExist {
			return false, nil
		}
		return false, describeStoreError(s.Dir, err)
	}
	defer h.close()
	return h.exists(key)
}

// Del removes key and fsyncs the directory. Missing keys are an error
// unless ignoreMissing is set, which makes the operation idempotent.
func (s *Store) Del(key string, ignoreMissing bool) error {
	if err := ValidateKey(key); err != nil {
		return err
	}
	h, err := openStore(s.Dir)
	if err != nil {
		if err == ErrNotExist && ignoreMissing {
			return nil
		}
		return describeStoreError(s.Dir, err)
	}
	defer h.close()
	h.lock()
	defer h.unlock()

	err = h.remove(key)
	if err == ErrNotExist {
		if ignoreMissing {
			return nil
		}
		return err
	}
	if err != nil {
		return err
	}
	// Metadata is auxiliary; a missing/broken sidecar must not fail the
	// delete that already succeeded.
	_ = h.remove(key + metaSuffix)
	return nil
}

func describeStoreError(dir string, err error) error {
	if err == ErrNotExist {
		return fmt.Errorf("密钥目录 %s 不存在（请先运行 sudo supd setup install，或设置 %s）", dir, EnvDir)
	}
	return err
}

func loadMeta(h storeHandle, key string) (Meta, bool) {
	b, err := h.read(key + metaSuffix)
	if err != nil {
		return Meta{}, false
	}
	var m Meta
	if err := json.Unmarshal(b, &m); err != nil {
		return Meta{}, false
	}
	return m, true
}

// IsEmptyValue reports whether data carries no secret. A single trailing
// CR/LF is ignored so that `echo "" | pass-add` is rejected, while the
// bytes themselves are still stored verbatim for non-empty input.
func IsEmptyValue(data []byte) bool {
	t := data
	if len(t) > 0 && t[len(t)-1] == '\n' {
		t = t[:len(t)-1]
		if len(t) > 0 && t[len(t)-1] == '\r' {
			t = t[:len(t)-1]
		}
	}
	return len(t) == 0
}

// ZeroBytes overwrites a secret buffer in place. It is a best-effort
// hygiene measure: Go may have copied the data (GC, page cache), so it
// is not a guarantee against a memory dump.
func ZeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// storeHandle is the platform-specific backend for a verified store.
type storeHandle interface {
	exists(name string) (bool, error)
	read(name string) ([]byte, error)
	write(name string, data []byte) error
	remove(name string) error
	list() ([]string, error)
	lock()
	unlock()
	close() error
}
