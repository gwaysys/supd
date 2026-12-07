package secret

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Vault is an unlocked store: it holds the DEK for one CLI operation and
// must be closed to zero the key material.
type Vault struct {
	store *Store
	dek   []byte
}

// Close wipes the in-memory DEK. The Vault must not be used afterwards.
func (v *Vault) Close() {
	ZeroBytes(v.dek)
	v.dek = nil
}

// Add encrypts data with the vault DEK and writes it atomically. The
// same key/force/exists semantics as Store.Add apply.
func (v *Vault) Add(key string, data []byte, force bool) (path string, created bool, err error) {
	if err := ValidateKey(key); err != nil {
		return "", false, err
	}
	if IsEmptyValue(data) {
		return "", false, ErrEmpty
	}
	if len(data) > MaxSize {
		return "", false, fmt.Errorf("密钥内容超过上限 %d 字节", MaxSize)
	}
	blob, err := encryptRecord(v.dek, data)
	if err != nil {
		return "", false, err
	}
	defer ZeroBytes(blob)

	h, err := openStore(v.store.Dir)
	if err != nil {
		return "", false, describeStoreError(v.store.Dir, err)
	}
	defer h.close()
	h.lock()
	defer h.unlock()

	// The marker must still exist; otherwise this store was downgraded
	// or the marker was deleted while we were unlocked.
	if _, err := readMarker(h); err != nil {
		return "", false, err
	}
	exists, err := h.exists(key)
	if err != nil {
		return "", false, err
	}
	if exists && !force {
		return "", false, ErrExists
	}
	if err := h.write(key, blob); err != nil {
		return "", false, err
	}
	bumpMeta(h, key)
	return v.store.Path(key), !exists, nil
}

// Get reads and decrypts one record.
func (v *Vault) Get(key string) ([]byte, error) {
	if err := ValidateKey(key); err != nil {
		return nil, err
	}
	h, err := openStore(v.store.Dir)
	if err != nil {
		return nil, describeStoreError(v.store.Dir, err)
	}
	defer h.close()
	blob, err := h.read(key)
	if err != nil {
		return nil, err
	}
	defer ZeroBytes(blob)
	return decryptRecord(v.dek, blob)
}

// Migrate initializes encryption when needed, then encrypts every
// plaintext record. It is idempotent: already-encrypted records are
// verified with the current DEK and left untouched.
func (s *Store) Migrate(password []byte, opts *KDFOptions) (converted int, already int, err error) {
	h, err := openStore(s.Dir)
	if err != nil {
		return 0, 0, describeStoreError(s.Dir, err)
	}
	defer h.close()
	h.lock()
	defer h.unlock()

	m, err := readMarker(h)
	var v *Vault
	if err == ErrNotEncrypted {
		next, dek, nerr := newMarker(password, opts)
		if nerr != nil {
			return 0, 0, nerr
		}
		if werr := writeMarker(h, next); werr != nil {
			ZeroBytes(dek)
			return 0, 0, werr
		}
		v = &Vault{store: s, dek: dek}
	} else if err != nil {
		return 0, 0, err
	} else {
		dek, uerr := unwrapDEK(m, password)
		if uerr != nil {
			return 0, 0, uerr
		}
		v = &Vault{store: s, dek: dek}
	}
	defer v.Close()

	names, err := h.list()
	if err != nil {
		return 0, 0, err
	}
	for _, name := range names {
		if skipStoreEntry(name) {
			continue
		}
		if err := ValidateKey(name); err != nil {
			return converted, already, fmt.Errorf("保险库中存在非法文件名 %q: %v", name, err)
		}
		blob, err := h.read(name)
		if err != nil {
			return converted, already, err
		}
		if isEncryptedRecord(blob) {
			if _, err := decryptRecord(v.dek, blob); err != nil {
				ZeroBytes(blob)
				return converted, already, fmt.Errorf("记录 %s 无法用当前密码解密: %v", name, err)
			}
			ZeroBytes(blob)
			already++
			continue
		}
		enc, err := encryptRecord(v.dek, blob)
		ZeroBytes(blob)
		if err != nil {
			return converted, already, err
		}
		if err := h.write(name, enc); err != nil {
			ZeroBytes(enc)
			return converted, already, err
		}
		ZeroBytes(enc)
		converted++
	}
	return converted, already, nil
}

// HasRecords reports whether the store contains at least one record
// (ignoring the marker, metadata and transient files).
func (s *Store) HasRecords() (bool, error) {
	h, err := openStore(s.Dir)
	if err != nil {
		if err == ErrNotExist {
			return false, nil
		}
		return false, describeStoreError(s.Dir, err)
	}
	defer h.close()
	names, err := h.list()
	if err != nil {
		return false, err
	}
	for _, name := range names {
		if !skipStoreEntry(name) {
			return true, nil
		}
	}
	return false, nil
}

func skipStoreEntry(name string) bool {
	if name == markerName {
		return true
	}
	if strings.HasSuffix(name, metaSuffix) {
		return true
	}
	if strings.HasPrefix(name, ".tmp-") {
		return true
	}
	if strings.HasPrefix(name, ".supd") {
		return true
	}
	return false
}

func bumpMeta(h storeHandle, key string) {
	now := time.Now().UTC().Format(time.RFC3339)
	m := Meta{Schema: 1, CreatedAt: now, UpdatedAt: now, Version: 1}
	if old, ok := loadMeta(h, key); ok {
		if old.CreatedAt != "" {
			m.CreatedAt = old.CreatedAt
		}
		m.Version = old.Version + 1
	}
	if b, err := json.Marshal(m); err == nil {
		_ = h.write(key+metaSuffix, append(b, '\n'))
	}
}
