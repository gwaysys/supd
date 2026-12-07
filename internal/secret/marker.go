package secret

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"
)

const (
	// markerName lives in the store directory. Keys starting with ".supd"
	// are rejected so this file can never collide with a record.
	markerName   = ".supd-store.json"
	markerSchema = 1
	markerFormat = "encrypted-v1"
	markerKDF    = "pbkdf2-hmac-sha256"
)

// markerFile is the on-disk JSON marker. It never contains the DEK in
// plaintext: wrapped_dek is AES-256-GCM(KEK, DEK), and KEK is derived
// from the password with the stored salt/iterations.
type markerFile struct {
	Schema     int    `json:"schema"`
	Format     string `json:"format"`
	KDF        string `json:"kdf"`
	Iterations int    `json:"iterations"`
	Salt       string `json:"salt"`
	WrapNonce  string `json:"wrap_nonce"`
	WrappedDEK string `json:"wrapped_dek"`
	CreatedAt  string `json:"created_at"`
	UpdatedAt  string `json:"updated_at"`
}

type storeMarker struct {
	file       markerFile
	salt       []byte
	wrapNonce  []byte
	wrappedDEK []byte
}

// aad binds the KDF parameters and nonce to the wrapped DEK. wrapped_dek
// itself is the AEAD output and is deliberately not part of the AAD.
func (m *storeMarker) aad() []byte {
	return []byte(fmt.Sprintf("supd-dek-wrap-v1|%d|%s|%s|%d|%s|%s",
		m.file.Schema, m.file.Format, m.file.KDF, m.file.Iterations,
		m.file.Salt, m.file.WrapNonce))
}

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func decodeB64(field, s string) ([]byte, error) {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("marker 字段 %s 不是合法 base64: %v", field, err)
	}
	return b, nil
}

func decodeMarker(raw []byte) (*storeMarker, error) {
	var f markerFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("解析保险库 marker 失败: %v", err)
	}
	if f.Schema != markerSchema || f.Format != markerFormat || f.KDF != markerKDF {
		return nil, ErrUnsupportedFormat
	}
	if err := validateIterations(f.Iterations); err != nil {
		return nil, err
	}
	salt, err := decodeB64("salt", f.Salt)
	if err != nil {
		return nil, err
	}
	nonce, err := decodeB64("wrap_nonce", f.WrapNonce)
	if err != nil {
		return nil, err
	}
	wrapped, err := decodeB64("wrapped_dek", f.WrappedDEK)
	if err != nil {
		return nil, err
	}
	if len(salt) != SaltSize || len(nonce) != NonceSize || len(wrapped) < DEKSize+16 {
		return nil, ErrUnsupportedFormat
	}
	return &storeMarker{file: f, salt: salt, wrapNonce: nonce, wrappedDEK: wrapped}, nil
}

func (m *storeMarker) encode() ([]byte, error) {
	b, err := json.Marshal(m.file)
	if err != nil {
		return nil, fmt.Errorf("编码保险库 marker 失败: %v", err)
	}
	return append(b, '\n'), nil
}

// wrapDEK builds a marker that wraps dek with a key derived from password.
func wrapDEK(dek, password []byte, iterations int) (*storeMarker, error) {
	if len(password) == 0 {
		return nil, ErrEmptyPassword
	}
	if len(password) > MaxPasswordSize {
		return nil, fmt.Errorf("密码过长（最多 %d 字节）", MaxPasswordSize)
	}
	if err := validateIterations(iterations); err != nil {
		return nil, err
	}
	if len(dek) != DEKSize {
		return nil, fmt.Errorf("DEK 长度错误")
	}
	salt, err := randomBytes(SaltSize)
	if err != nil {
		return nil, err
	}
	nonce, err := randomBytes(NonceSize)
	if err != nil {
		return nil, err
	}
	kek := pbkdf2Key(password, salt, iterations, KEKSize)
	defer ZeroBytes(kek)

	now := time.Now().UTC().Format(time.RFC3339)
	m := &storeMarker{salt: salt, wrapNonce: nonce}
	m.file = markerFile{
		Schema: markerSchema, Format: markerFormat, KDF: markerKDF,
		Iterations: iterations, Salt: b64(salt), WrapNonce: b64(nonce),
		CreatedAt: now, UpdatedAt: now,
	}
	wrapped, err := sealWithKey(kek, nonce, dek, m.aad())
	if err != nil {
		return nil, err
	}
	m.wrappedDEK = wrapped
	m.file.WrappedDEK = b64(wrapped)
	return m, nil
}

func newMarker(password []byte, opts *KDFOptions) (*storeMarker, []byte, error) {
	iterations := DefaultKDFIterations
	if opts != nil && opts.Iterations != 0 {
		iterations = opts.Iterations
	}
	dek, err := randomBytes(DEKSize)
	if err != nil {
		return nil, nil, err
	}
	m, err := wrapDEK(dek, password, iterations)
	if err != nil {
		ZeroBytes(dek)
		return nil, nil, err
	}
	return m, dek, nil
}

func unwrapDEK(m *storeMarker, password []byte) ([]byte, error) {
	if len(password) == 0 {
		return nil, ErrEmptyPassword
	}
	if len(password) > MaxPasswordSize {
		return nil, fmt.Errorf("密码过长（最多 %d 字节）", MaxPasswordSize)
	}
	kek := pbkdf2Key(password, m.salt, m.file.Iterations, KEKSize)
	defer ZeroBytes(kek)
	dek, err := openWithKey(kek, m.wrapNonce, m.wrappedDEK, m.aad())
	if err != nil {
		return nil, ErrBadPassword
	}
	if len(dek) != DEKSize {
		return nil, ErrBadPassword
	}
	return dek, nil
}

func readMarker(h storeHandle) (*storeMarker, error) {
	raw, err := h.read(markerName)
	if err == ErrNotExist {
		return nil, ErrNotEncrypted
	}
	if err != nil {
		return nil, err
	}
	return decodeMarker(raw)
}

func writeMarker(h storeHandle, m *storeMarker) error {
	raw, err := m.encode()
	if err != nil {
		return err
	}
	return h.write(markerName, raw)
}

// IsEncrypted reports whether the store contains a valid encryption
// marker. A missing marker means a legacy plaintext store.
func (s *Store) IsEncrypted() (bool, error) {
	h, err := openStore(s.Dir)
	if err != nil {
		if err == ErrNotExist {
			return false, nil
		}
		return false, describeStoreError(s.Dir, err)
	}
	defer h.close()
	if _, err := readMarker(h); err != nil {
		if err == ErrNotEncrypted {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// InitEncryption creates a new marker and returns an unlocked Vault. It
// must only be used on an empty/uninitialized store.
func (s *Store) InitEncryption(password []byte, opts *KDFOptions) (*Vault, error) {
	h, err := openStore(s.Dir)
	if err != nil {
		return nil, describeStoreError(s.Dir, err)
	}
	defer h.close()
	h.lock()
	defer h.unlock()

	if _, err := readMarker(h); err == nil {
		return nil, fmt.Errorf("保险库已加密，请直接使用密码解锁")
	} else if err != ErrNotEncrypted {
		return nil, err
	}
	m, dek, err := newMarker(password, opts)
	if err != nil {
		return nil, err
	}
	if err := writeMarker(h, m); err != nil {
		ZeroBytes(dek)
		return nil, err
	}
	return &Vault{store: s, dek: dek}, nil
}

// Unlock verifies the password against the marker and returns a Vault
// holding the DEK for the duration of one command.
func (s *Store) Unlock(password []byte) (*Vault, error) {
	h, err := openStore(s.Dir)
	if err != nil {
		return nil, describeStoreError(s.Dir, err)
	}
	defer h.close()
	m, err := readMarker(h)
	if err != nil {
		return nil, err
	}
	dek, err := unwrapDEK(m, password)
	if err != nil {
		return nil, err
	}
	return &Vault{store: s, dek: dek}, nil
}

// Rekey re-wraps the existing DEK with a new password. Records are not
// touched, so a crash can only lose the marker update (which is atomic).
func (s *Store) Rekey(oldPassword, newPassword []byte) error {
	if len(newPassword) == 0 {
		return ErrEmptyPassword
	}
	h, err := openStore(s.Dir)
	if err != nil {
		return describeStoreError(s.Dir, err)
	}
	defer h.close()
	h.lock()
	defer h.unlock()

	m, err := readMarker(h)
	if err != nil {
		return err
	}
	dek, err := unwrapDEK(m, oldPassword)
	if err != nil {
		return err
	}
	defer ZeroBytes(dek)
	next, err := wrapDEK(dek, newPassword, m.file.Iterations)
	if err != nil {
		return err
	}
	next.file.CreatedAt = m.file.CreatedAt
	return writeMarker(h, next)
}
