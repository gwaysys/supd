package ctl

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"io"
	"io/ioutil"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gwaysys/supd/internal/secret"
)

type fakeTerminal struct {
	tty     bool
	inputs  [][]byte
	prompts []string
}

func (f *fakeTerminal) IsTerminal(*os.File) bool { return f.tty }

func (f *fakeTerminal) ReadSecret(_ *os.File, _ *bufio.Reader, prompt string, _ io.Writer) ([]byte, error) {
	f.prompts = append(f.prompts, prompt)
	if len(f.inputs) == 0 {
		return nil, io.EOF
	}
	v := f.inputs[0]
	f.inputs = f.inputs[1:]
	return v, nil
}

func ctlTempDir(t *testing.T) string {
	t.Helper()
	dir, err := ioutil.TempDir("", "supd-ctl-test-")
	if err != nil {
		t.Fatalf("TempDir: %v", err)
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	return dir
}

func cleanupCtlDir(t *testing.T, dir string) {
	_ = os.Chmod(dir, 0700)
	_ = os.RemoveAll(dir)
}

func withFastKDF(t *testing.T) func() {
	t.Helper()
	old := initKDF
	initKDF = &secret.KDFOptions{Iterations: 1000}
	return func() { initKDF = old }
}

func initEncrypted(t *testing.T, dir, password string) {
	t.Helper()
	vault, err := secret.New(dir).InitEncryption([]byte(password), &secret.KDFOptions{Iterations: 1000})
	if err != nil {
		t.Fatalf("InitEncryption: %v", err)
	}
	vault.Close()
}

func TestSingleKeyArg(t *testing.T) {
	if _, err := singleKeyArg(nil); err == nil {
		t.Fatal("zero args should fail")
	}
	if _, err := singleKeyArg([]string{"a", "b"}); err == nil {
		t.Fatal("two args should fail")
	}
	if _, err := singleKeyArg([]string{"bad key"}); err == nil {
		t.Fatal("invalid key should fail")
	}
	if _, err := singleKeyArg([]string{".supd-store"}); err == nil {
		t.Fatal("reserved prefix should fail")
	}
	got, err := singleKeyArg([]string{"db.pass"})
	if err != nil || got != "db.pass" {
		t.Fatalf("singleKeyArg = %q, %v", got, err)
	}
}

func TestRunPassAddInitAndGet(t *testing.T) {
	defer withFastKDF(t)()
	dir := ctlTempDir(t)
	defer cleanupCtlDir(t, dir)

	term := &fakeTerminal{tty: true, inputs: [][]byte{
		[]byte("s3cr3t"), []byte("s3cr3t"), []byte("pw"), []byte("pw"),
	}}
	var out, errb bytes.Buffer
	if err := runPassAdd(&PassAddCommand{Dir: dir, FD: -1, PasswordFD: -1},
		"k", os.Stdin, &out, &errb, term); err != nil {
		t.Fatalf("runPassAdd init: %v", err)
	}
	if strings.Contains(out.String(), "s3cr3t") || strings.Contains(out.String(), "pw") {
		t.Fatalf("stdout leaked secret/password: %q", out.String())
	}
	enc, err := secret.New(dir).IsEncrypted()
	if err != nil || !enc {
		t.Fatalf("store should be encrypted: enc=%v err=%v", enc, err)
	}

	getTerm := &fakeTerminal{tty: true, inputs: [][]byte{[]byte("pw")}}
	var got bytes.Buffer
	var getErr bytes.Buffer
	if err := runPassGet(&PassGetCommand{Dir: dir, PasswordFD: -1},
		"k", &got, &getErr, getTerm); err != nil {
		t.Fatalf("runPassGet: %v", err)
	}
	if got.String() != "s3cr3t" {
		t.Fatalf("get = %q", got.String())
	}
	if strings.Contains(getErr.String(), "warning") {
		t.Fatalf("encrypted get should not warn: %q", getErr.String())
	}

	badTerm := &fakeTerminal{tty: true, inputs: [][]byte{[]byte("bad")}}
	if err := runPassGet(&PassGetCommand{Dir: dir, PasswordFD: -1},
		"k", ioutil.Discard, ioutil.Discard, badTerm); err != secret.ErrBadPassword {
		t.Fatalf("wrong password error = %v, want ErrBadPassword", err)
	}
}

func TestRunPassAddExistingStore(t *testing.T) {
	defer withFastKDF(t)()
	dir := ctlTempDir(t)
	defer cleanupCtlDir(t, dir)
	initEncrypted(t, dir, "pw")

	term := &fakeTerminal{tty: true, inputs: [][]byte{
		[]byte("one"), []byte("one"), []byte("pw"),
	}}
	var out, errb bytes.Buffer
	if err := runPassAdd(&PassAddCommand{Dir: dir, FD: -1, PasswordFD: -1},
		"k", os.Stdin, &out, &errb, term); err != nil {
		t.Fatalf("runPassAdd existing: %v", err)
	}
	if len(term.prompts) != 3 || term.prompts[2] != "Password: " {
		t.Fatalf("prompts = %v", term.prompts)
	}
}

func TestRunPassAddPasswordMismatch(t *testing.T) {
	defer withFastKDF(t)()
	dir := ctlTempDir(t)
	defer cleanupCtlDir(t, dir)

	term := &fakeTerminal{tty: true, inputs: [][]byte{
		[]byte("s"), []byte("s"), []byte("pw1"), []byte("pw2"),
	}}
	var out, errb bytes.Buffer
	if err := runPassAdd(&PassAddCommand{Dir: dir, FD: -1, PasswordFD: -1},
		"k", os.Stdin, &out, &errb, term); err == nil {
		t.Fatal("password mismatch should fail")
	}
	if enc, _ := secret.New(dir).IsEncrypted(); enc {
		t.Fatal("marker must not be created on password mismatch")
	}
}

func TestRunPassAddLegacyStoreNeedsMigrate(t *testing.T) {
	dir := ctlTempDir(t)
	defer cleanupCtlDir(t, dir)
	if _, _, err := secret.New(dir).Add("old", []byte("v"), false); err != nil {
		t.Fatal(err)
	}
	term := &fakeTerminal{tty: true, inputs: [][]byte{
		[]byte("new"), []byte("new"),
	}}
	var out, errb bytes.Buffer
	err := runPassAdd(&PassAddCommand{Dir: dir, FD: -1, PasswordFD: -1},
		"k", os.Stdin, &out, &errb, term)
	if err == nil || !strings.Contains(err.Error(), "pass-migrate") {
		t.Fatalf("error = %v, want migrate hint", err)
	}
}

func TestRunPassAddNonTTYPipe(t *testing.T) {
	defer withFastKDF(t)()
	dir := ctlTempDir(t)
	defer cleanupCtlDir(t, dir)

	secretR, secretW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("piped\x00secret")
	go func() {
		secretW.Write(payload)
		secretW.Close()
	}()
	defer secretR.Close()

	pwR, pwW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		pwW.WriteString("pw\npw\n")
		pwW.Close()
	}()

	var out, errb bytes.Buffer
	c := &PassAddCommand{Dir: dir, FD: -1, PasswordFD: int(pwR.Fd())}
	if err := runPassAdd(c, "k", secretR, &out, &errb, &fakeTerminal{tty: false}); err != nil {
		t.Fatalf("runPassAdd pipe: %v", err)
	}
	vault, err := secret.New(dir).Unlock([]byte("pw"))
	if err != nil {
		t.Fatal(err)
	}
	defer vault.Close()
	got, err := vault.Get("k")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("piped secret bytes differ: %q", got)
	}
}

func TestReadSecretInputFromFD(t *testing.T) {
	dir := ctlTempDir(t)
	defer cleanupCtlDir(t, dir)
	src := filepath.Join(dir, "input")
	if err := ioutil.WriteFile(src, []byte("from-fd"), 0400); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	got, err := readSecretInput(nil, int(f.Fd()), &fakeTerminal{}, nil, ioutil.Discard)
	if err != nil {
		t.Fatalf("readSecretInput fd: %v", err)
	}
	if string(got) != "from-fd" {
		t.Fatalf("fd secret = %q", got)
	}
}

func TestReadPasswordFromFD(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		w.WriteString("pw1\npw2\n")
		w.Close()
	}()
	if _, err := readPassword(&fakeTerminal{tty: false}, int(r.Fd()), nil,
		[]string{"Password: ", "Confirm password: "}, ioutil.Discard); err == nil {
		t.Fatal("mismatched fd passwords should fail")
	}
}

func TestReadPasswordNonTTYRejected(t *testing.T) {
	if _, err := readPassword(&fakeTerminal{tty: false}, -1, nil,
		[]string{"Password: "}, ioutil.Discard); err == nil {
		t.Fatal("non-tty password input without --password-fd should fail")
	}
}

func TestIsEmptyValue(t *testing.T) {
	empty := [][]byte{nil, {}, []byte("\n"), []byte("\r\n")}
	for _, b := range empty {
		if !secret.IsEmptyValue(b) {
			t.Errorf("%q should be empty", b)
		}
	}
	for _, b := range [][]byte{[]byte("x"), []byte("x\n"), []byte("\x00")} {
		if secret.IsEmptyValue(b) {
			t.Errorf("%q should not be empty", b)
		}
	}
}

func TestReadLimitedOversize(t *testing.T) {
	exact := bytes.Repeat([]byte("a"), 1024*1024+1)
	if _, err := readLimited(bytes.NewReader(exact)); err == nil {
		t.Fatal("oversize input should fail")
	}
}

func TestRunPassGetByteExact(t *testing.T) {
	defer withFastKDF(t)()
	dir := ctlTempDir(t)
	defer cleanupCtlDir(t, dir)
	initEncrypted(t, dir, "pw")

	vault, err := secret.New(dir).Unlock([]byte("pw"))
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("abc\x00\n")
	if _, _, err := vault.Add("k", payload, false); err != nil {
		vault.Close()
		t.Fatal(err)
	}
	vault.Close()

	var out, errb bytes.Buffer
	term := &fakeTerminal{tty: true, inputs: [][]byte{[]byte("pw")}}
	if err := runPassGet(&PassGetCommand{Dir: dir, PasswordFD: -1}, "k", &out, &errb, term); err != nil {
		t.Fatalf("runPassGet: %v", err)
	}
	if !bytes.Equal(out.Bytes(), payload) {
		t.Fatalf("stdout = %q, want %q", out.Bytes(), payload)
	}
}

func TestRunPassGetBase64NoNewline(t *testing.T) {
	defer withFastKDF(t)()
	dir := ctlTempDir(t)
	defer cleanupCtlDir(t, dir)
	initEncrypted(t, dir, "pw")
	vault, _ := secret.New(dir).Unlock([]byte("pw"))
	if _, _, err := vault.Add("k", []byte("abc"), false); err != nil {
		vault.Close()
		t.Fatal(err)
	}
	vault.Close()

	var out, errb bytes.Buffer
	term := &fakeTerminal{tty: true, inputs: [][]byte{[]byte("pw")}}
	if err := runPassGet(&PassGetCommand{Dir: dir, Base64: true, PasswordFD: -1}, "k", &out, &errb, term); err != nil {
		t.Fatalf("runPassGet base64: %v", err)
	}
	want := base64.StdEncoding.EncodeToString([]byte("abc"))
	if out.String() != want {
		t.Fatalf("base64 output = %q, want %q", out.String(), want)
	}
}

func TestRunPassGetLegacyWarns(t *testing.T) {
	dir := ctlTempDir(t)
	defer cleanupCtlDir(t, dir)
	if _, _, err := secret.New(dir).Add("k", []byte("plain"), false); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if err := runPassGet(&PassGetCommand{Dir: dir, PasswordFD: -1}, "k", &out, &errb, &fakeTerminal{tty: false}); err != nil {
		t.Fatalf("runPassGet legacy: %v", err)
	}
	if out.String() != "plain" {
		t.Fatalf("output = %q", out.String())
	}
	if !strings.Contains(errb.String(), "warning") {
		t.Fatalf("expected plaintext warning, got %q", errb.String())
	}
}

func TestRunPassDelIdempotent(t *testing.T) {
	dir := ctlTempDir(t)
	defer cleanupCtlDir(t, dir)
	if _, _, err := secret.New(dir).Add("k", []byte("v"), false); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runPassDel(&PassDelCommand{Dir: dir}, "k", &out); err != nil {
		t.Fatalf("first del: %v", err)
	}
	if err := runPassDel(&PassDelCommand{Dir: dir}, "k", &out); err == nil {
		t.Fatal("second del should fail without --ignore-missing")
	}
	if err := runPassDel(&PassDelCommand{Dir: dir, IgnoreMissing: true}, "k", &out); err != nil {
		t.Fatalf("del --ignore-missing: %v", err)
	}
}

func TestRunPassDelEncryptedNeedsNoPassword(t *testing.T) {
	defer withFastKDF(t)()
	dir := ctlTempDir(t)
	defer cleanupCtlDir(t, dir)
	initEncrypted(t, dir, "pw")
	vault, _ := secret.New(dir).Unlock([]byte("pw"))
	if _, _, err := vault.Add("k", []byte("v"), false); err != nil {
		vault.Close()
		t.Fatal(err)
	}
	vault.Close()

	var out bytes.Buffer
	if err := runPassDel(&PassDelCommand{Dir: dir}, "k", &out); err != nil {
		t.Fatalf("del encrypted: %v", err)
	}
}

func TestRunPassMigrate(t *testing.T) {
	defer withFastKDF(t)()
	dir := ctlTempDir(t)
	defer cleanupCtlDir(t, dir)
	store := secret.New(dir)
	if _, _, err := store.Add("a", []byte("one"), false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Add("b", []byte("two"), false); err != nil {
		t.Fatal(err)
	}

	var out, errb bytes.Buffer
	term := &fakeTerminal{tty: true, inputs: [][]byte{[]byte("pw"), []byte("pw")}}
	if err := runPassMigrate(&PassMigrateCommand{Dir: dir, PasswordFD: -1}, &out, &errb, term); err != nil {
		t.Fatalf("runPassMigrate: %v", err)
	}
	if !strings.Contains(out.String(), "encrypted 2 record") {
		t.Fatalf("migrate output = %q", out.String())
	}
	if _, err := store.Get("a"); err != secret.ErrStoreEncrypted {
		t.Fatalf("plaintext Get after migration = %v, want ErrStoreEncrypted", err)
	}
	vault, err := store.Unlock([]byte("pw"))
	if err != nil {
		t.Fatal(err)
	}
	defer vault.Close()
	if got, _ := vault.Get("a"); string(got) != "one" {
		t.Fatalf("migrated a = %q", got)
	}
	if got, _ := vault.Get("b"); string(got) != "two" {
		t.Fatalf("migrated b = %q", got)
	}
}

func TestRunPassRekey(t *testing.T) {
	defer withFastKDF(t)()
	dir := ctlTempDir(t)
	defer cleanupCtlDir(t, dir)
	initEncrypted(t, dir, "old")
	vault, _ := secret.New(dir).Unlock([]byte("old"))
	if _, _, err := vault.Add("k", []byte("v"), false); err != nil {
		vault.Close()
		t.Fatal(err)
	}
	vault.Close()

	var out, errb bytes.Buffer
	term := &fakeTerminal{tty: true, inputs: [][]byte{
		[]byte("old"), []byte("new"), []byte("new"),
	}}
	if err := runPassRekey(&PassRekeyCommand{Dir: dir, OldPasswordFD: -1, NewPasswordFD: -1},
		&out, &errb, term); err != nil {
		t.Fatalf("runPassRekey: %v", err)
	}
	if _, err := secret.New(dir).Unlock([]byte("old")); err != secret.ErrBadPassword {
		t.Fatalf("old password after rekey = %v, want ErrBadPassword", err)
	}
	newVault, err := secret.New(dir).Unlock([]byte("new"))
	if err != nil {
		t.Fatalf("new password after rekey: %v", err)
	}
	defer newVault.Close()
	if got, _ := newVault.Get("k"); string(got) != "v" {
		t.Fatalf("record after rekey = %q", got)
	}
}
