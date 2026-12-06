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
	got, err := singleKeyArg([]string{"db.pass"})
	if err != nil || got != "db.pass" {
		t.Fatalf("singleKeyArg = %q, %v", got, err)
	}
}

func TestRunPassAddTTYConfirm(t *testing.T) {
	dir := ctlTempDir(t)
	defer cleanupCtlDir(t, dir)

	term := &fakeTerminal{tty: true, inputs: [][]byte{[]byte("s3cr3t"), []byte("s3cr3t")}}
	var out, errb bytes.Buffer
	c := &PassAddCommand{Dir: dir, FD: -1}
	if err := runPassAdd(c, "k", os.Stdin, &out, &errb, term); err != nil {
		t.Fatalf("runPassAdd: %v", err)
	}
	if strings.Contains(out.String(), "s3cr3t") {
		t.Fatalf("stdout leaked the secret: %q", out.String())
	}
	if !strings.Contains(out.String(), "added key=k") {
		t.Fatalf("stdout = %q", out.String())
	}
	if len(term.prompts) != 2 {
		t.Fatalf("prompts = %v, want two prompts", term.prompts)
	}
	got, err := secret.New(dir).Get("k")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "s3cr3t" {
		t.Fatalf("stored = %q", got)
	}
}

func TestRunPassAddTTYMismatch(t *testing.T) {
	dir := ctlTempDir(t)
	defer cleanupCtlDir(t, dir)

	term := &fakeTerminal{tty: true, inputs: [][]byte{[]byte("one"), []byte("two")}}
	var out, errb bytes.Buffer
	c := &PassAddCommand{Dir: dir, FD: -1}
	if err := runPassAdd(c, "k", os.Stdin, &out, &errb, term); err == nil {
		t.Fatal("mismatched confirmation should fail")
	}
	if ok, _ := secret.New(dir).Exists("k"); ok {
		t.Fatal("secret must not be stored on mismatch")
	}
}

func TestRunPassAddTTYEmpty(t *testing.T) {
	dir := ctlTempDir(t)
	defer cleanupCtlDir(t, dir)

	term := &fakeTerminal{tty: true, inputs: [][]byte{{}, {}}}
	var out, errb bytes.Buffer
	c := &PassAddCommand{Dir: dir, FD: -1}
	if err := runPassAdd(c, "k", os.Stdin, &out, &errb, term); err == nil {
		t.Fatal("empty secret should be rejected")
	}
}

func TestRunPassAddNonTTYPipe(t *testing.T) {
	dir := ctlTempDir(t)
	defer cleanupCtlDir(t, dir)

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("piped\x00secret")
	go func() {
		w.Write(payload)
		w.Close()
	}()
	defer r.Close()

	var out, errb bytes.Buffer
	c := &PassAddCommand{Dir: dir, FD: -1}
	term := &fakeTerminal{tty: false}
	if err := runPassAdd(c, "k", r, &out, &errb, term); err != nil {
		t.Fatalf("runPassAdd pipe: %v", err)
	}
	got, err := secret.New(dir).Get("k")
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

	got, err := readSecretInput(nil, int(f.Fd()), &fakeTerminal{}, ioutil.Discard)
	if err != nil {
		t.Fatalf("readSecretInput fd: %v", err)
	}
	if string(got) != "from-fd" {
		t.Fatalf("fd secret = %q", got)
	}
}

func TestIsEmptyValue(t *testing.T) {
	// Kept here as a CLI-level guard: echo "" must not create a record.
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
	dir := ctlTempDir(t)
	defer cleanupCtlDir(t, dir)

	store := secret.New(dir)
	payload := []byte("abc\x00\n")
	if _, _, err := store.Add("k", payload, false); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	c := &PassGetCommand{Dir: dir}
	if err := runPassGet(c, "k", &out); err != nil {
		t.Fatalf("runPassGet: %v", err)
	}
	if !bytes.Equal(out.Bytes(), payload) {
		t.Fatalf("stdout = %q, want %q", out.Bytes(), payload)
	}
}

func TestRunPassGetBase64NoNewline(t *testing.T) {
	dir := ctlTempDir(t)
	defer cleanupCtlDir(t, dir)

	payload := []byte("abc")
	if _, _, err := secret.New(dir).Add("k", payload, false); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	c := &PassGetCommand{Dir: dir, Base64: true}
	if err := runPassGet(c, "k", &out); err != nil {
		t.Fatalf("runPassGet base64: %v", err)
	}
	want := base64.StdEncoding.EncodeToString(payload)
	if out.String() != want {
		t.Fatalf("base64 output = %q, want %q (no trailing newline)", out.String(), want)
	}
}

func TestRunPassDelIdempotent(t *testing.T) {
	dir := ctlTempDir(t)
	defer cleanupCtlDir(t, dir)

	store := secret.New(dir)
	if _, _, err := store.Add("k", []byte("v"), false); err != nil {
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
