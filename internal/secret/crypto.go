package secret

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
)

const (
	// DefaultKDFIterations is the PBKDF2-HMAC-SHA256 work factor used for
	// new markers. It can be raised later; each marker stores its value.
	DefaultKDFIterations = 210000
	// MinKDFIterations / MaxKDFIterations bound values read from a marker
	// so a tampered marker cannot turn a read into an endless CPU burn.
	MinKDFIterations = 1000
	MaxKDFIterations = 10000000

	SaltSize  = 16
	NonceSize = 12
	DEKSize   = 32
	KEKSize   = 32

	MaxPasswordSize = 1024
)

// KDFOptions controls the work factor of a newly created marker.
type KDFOptions struct {
	Iterations int
}

// DefaultKDFOptions returns the production defaults.
func DefaultKDFOptions() *KDFOptions {
	return &KDFOptions{Iterations: DefaultKDFIterations}
}

var (
	// ErrBadPassword means the marker DEK could not be unwrapped.
	ErrBadPassword = errors.New("密码错误或保险库数据已损坏")
	// ErrEmptyPassword rejects an empty password.
	ErrEmptyPassword = errors.New("密码不能为空")
	// ErrNotEncrypted means the store has no encrypted-v1 marker.
	ErrNotEncrypted = errors.New("保险库尚未启用加密，请先运行 supd ctl pass-migrate")
	// ErrStoreEncrypted means a plaintext-only API was used on an
	// encrypted store.
	ErrStoreEncrypted = errors.New("保险库已启用加密，请使用带密码的接口")
	// ErrPlaintextRecord means an encrypted store still contains a
	// record that has not been migrated.
	ErrPlaintextRecord = errors.New("记录仍为明文，请运行 supd ctl pass-migrate")
	// ErrMarkerMissing means a record is encrypted but the marker is gone.
	ErrMarkerMissing = errors.New("记录已加密但保险库 marker 丢失，无法解锁")
	// ErrRecordCorrupt means the record envelope failed authentication.
	ErrRecordCorrupt = errors.New("密钥记录已损坏或被篡改")
	// ErrUnsupportedFormat rejects unknown marker formats.
	ErrUnsupportedFormat = errors.New("不支持的保险库格式，请升级 supd")
)

// pbkdf2Key implements PBKDF2 (RFC 8018) with HMAC-SHA256.
func pbkdf2Key(password, salt []byte, iterations, keyLen int) []byte {
	if iterations < 1 {
		iterations = 1
	}
	hLen := sha256.Size
	blocks := (keyLen + hLen - 1) / hLen
	out := make([]byte, 0, blocks*hLen)
	mac := hmac.New(sha256.New, password)
	var counter [4]byte
	u := make([]byte, hLen)
	t := make([]byte, hLen)
	for block := 1; block <= blocks; block++ {
		binary.BigEndian.PutUint32(counter[:], uint32(block))
		mac.Reset()
		mac.Write(salt)
		mac.Write(counter[:])
		u = mac.Sum(u[:0])
		copy(t, u)
		for n := 1; n < iterations; n++ {
			mac.Reset()
			mac.Write(u)
			u = mac.Sum(u[:0])
			for i := 0; i < hLen; i++ {
				t[i] ^= u[i]
			}
		}
		out = append(out, t...)
	}
	return out[:keyLen]
}

func randomBytes(n int) ([]byte, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return nil, fmt.Errorf("生成随机数失败: %v", err)
	}
	return b, nil
}

func newAEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("初始化 AES 失败: %v", err)
	}
	return cipher.NewGCM(block)
}

func sealWithKey(key, nonce, plaintext, aad []byte) ([]byte, error) {
	aead, err := newAEAD(key)
	if err != nil {
		return nil, err
	}
	return aead.Seal(nil, nonce, plaintext, aad), nil
}

func openWithKey(key, nonce, ciphertext, aad []byte) ([]byte, error) {
	aead, err := newAEAD(key)
	if err != nil {
		return nil, err
	}
	return aead.Open(nil, nonce, ciphertext, aad)
}

// Record envelope: magic(8) || version(1) || nonce(12) || ciphertext+tag.
var recordMagic = [8]byte{'S', 'U', 'P', 'D', 'S', 'C', 'R', 'T'}

const (
	recordVersion  = 1
	recordHeader   = 8 + 1 + NonceSize
	recordAuthPart = 8 + 1
)

func isEncryptedRecord(b []byte) bool {
	return len(b) >= len(recordMagic) && bytes.Equal(b[:len(recordMagic)], recordMagic[:])
}

func encryptRecord(dek, plaintext []byte) ([]byte, error) {
	nonce, err := randomBytes(NonceSize)
	if err != nil {
		return nil, err
	}
	header := make([]byte, 0, recordHeader)
	header = append(header, recordMagic[:]...)
	header = append(header, recordVersion)
	header = append(header, nonce...)
	ciphertext, err := sealWithKey(dek, nonce, plaintext, header[:recordAuthPart])
	if err != nil {
		return nil, err
	}
	return append(header, ciphertext...), nil
}

func decryptRecord(dek, blob []byte) ([]byte, error) {
	if len(blob) < len(recordMagic) || !bytes.Equal(blob[:len(recordMagic)], recordMagic[:]) {
		return nil, ErrPlaintextRecord
	}
	if len(blob) < recordHeader+16 {
		return nil, ErrRecordCorrupt
	}
	if blob[len(recordMagic)] != recordVersion {
		return nil, fmt.Errorf("%v: 未知记录版本 %d", ErrRecordCorrupt, blob[len(recordMagic)])
	}
	nonce := blob[len(recordMagic)+1 : recordHeader]
	plaintext, err := openWithKey(dek, nonce, blob[recordHeader:], blob[:recordAuthPart])
	if err != nil {
		return nil, ErrRecordCorrupt
	}
	return plaintext, nil
}

func validateIterations(n int) error {
	if n < MinKDFIterations || n > MaxKDFIterations {
		return fmt.Errorf("KDF 迭代次数 %d 超出允许范围 [%d,%d]", n, MinKDFIterations, MaxKDFIterations)
	}
	return nil
}
