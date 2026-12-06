package secret

import (
	"bytes"
	"encoding/json"
	"io/ioutil"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// --- go1.10 兼容测试助手（与 internal/setup/setup_test.go 同风格） ---

func tempDir(t *testing.T) string {
	t.Helper()
	dir, err := ioutil.TempDir("", "supd-secret-test-")
	if err != nil {
		t.Fatalf("TempDir: %v", err)
	}
	return dir
}

func setenv(k, v string) func() {
	old, ok := os.LookupEnv(k)
	os.Setenv(k, v)
	return func() {
		if ok {
			os.Setenv(k, old)
		} else {
			os.Unsetenv(k)
		}
	}
}

func newTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := tempDir(t)
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatalf("chmod temp dir: %v", err)
	}
	return New(dir), dir
}

func cleanupStore(t *testing.T, dir string) {
	_ = os.Chmod(dir, 0700)
	_ = os.RemoveAll(dir)
}

func TestValidateKey(t *testing.T) {
	valid := []string{"a", "A", "db.pass", "svc_token-1", "0", "a.b_c-d"}
	for _, k := range valid {
		if err := ValidateKey(k); err != nil {
			t.Errorf("ValidateKey(%q) = %v, want nil", k, err)
		}
	}
	invalid := []string{
		"", ".", "..", "../x", "a/b", "a b", "a\tb", "a\nb",
		"k.meta", "x.meta", strings.Repeat("a", 65), "密钥", "a:b", "a*",
	}
	for _, k := range invalid {
		if err := ValidateKey(k); err == nil {
			t.Errorf("ValidateKey(%q) = nil, want error", k)
		}
	}
}

func TestResolveDirPrecedence(t *testing.T) {
	defer setenv(EnvDir, "/from/env")()
	if got := ResolveDir("/from/flag"); got != "/from/flag" {
		t.Errorf("flag should win: got %q", got)
	}
	if got := ResolveDir(""); got != "/from/env" {
		t.Errorf("env should win over default: got %q", got)
	}
	defer setenv(EnvDir, "")()
	os.Unsetenv(EnvDir)
	if got := ResolveDir(""); got != DefaultDir {
		t.Errorf("default = %q, want %q", got, DefaultDir)
	}
}

func TestAddGetDelRoundTrip(t *testing.T) {
	s, dir := newTestStore(t)
	defer cleanupStore(t, dir)

	secret := []byte("p@ss\x00word\nwith binary \xff")
	path, created, err := s.Add("db.pass", secret, false)
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if !created {
		t.Fatal("Add should report created=true")
	}
	if path != filepath.Join(dir, "db.pass") {
		t.Fatalf("path = %q", path)
	}

	di, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if di.Mode().Perm() != 0700 {
		t.Fatalf("dir mode = %04o, want 0700", di.Mode().Perm())
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0600 {
		t.Fatalf("file mode = %04o, want 0600", fi.Mode().Perm())
	}

	raw, err := ioutil.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, secret) {
		t.Fatalf("stored bytes differ: %q", raw)
	}

	got, err := s.Get("db.pass")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !bytes.Equal(got, secret) {
		t.Fatalf("Get bytes differ: %q", got)
	}

	if err := s.Del("db.pass", false); err != nil {
		t.Fatalf("Del: %v", err)
	}
	if _, err := s.Get("db.pass"); err == nil {
		t.Fatal("Get after Del should fail")
	}
	if err := s.Del("db.pass", true); err != nil {
		t.Fatalf("Del --ignore-missing: %v", err)
	}
	if err := s.Del("db.pass", false); err == nil {
		t.Fatal("Del missing without ignore should fail")
	}
}

func TestAddRejectsExistingUnlessForce(t *testing.T) {
	s, dir := newTestStore(t)
	defer cleanupStore(t, dir)

	if _, _, err := s.Add("k", []byte("one"), false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Add("k", []byte("two"), false); err != ErrExists {
		t.Fatalf("second Add error = %v, want ErrExists", err)
	}
	_, created, err := s.Add("k", []byte("two"), true)
	if err != nil {
		t.Fatalf("force Add: %v", err)
	}
	if created {
		t.Fatal("force overwrite should report created=false")
	}
	got, _ := s.Get("k")
	if string(got) != "two" {
		t.Fatalf("value = %q", got)
	}

	metaRaw, err := ioutil.ReadFile(s.MetaPath("k"))
	if err != nil {
		t.Fatalf("read meta: %v", err)
	}
	var m Meta
	if err := json.Unmarshal(metaRaw, &m); err != nil {
		t.Fatalf("meta json: %v", err)
	}
	if m.Version != 2 {
		t.Fatalf("meta version = %d, want 2", m.Version)
	}
	if m.CreatedAt == "" || m.UpdatedAt == "" {
		t.Fatalf("meta timestamps empty: %+v", m)
	}
	if bytes.Contains(metaRaw, []byte("two")) {
		t.Fatal("meta must not contain the secret plaintext")
	}
}

func TestAddRejectsEmpty(t *testing.T) {
	s, dir := newTestStore(t)
	defer cleanupStore(t, dir)
	for _, data := range [][]byte{nil, {}, []byte("\n"), []byte("\r\n")} {
		if _, _, err := s.Add("k", data, false); err != ErrEmpty {
			t.Errorf("Add(%q) error = %v, want ErrEmpty", data, err)
		}
	}
}

func TestAddRejectsOversize(t *testing.T) {
	s, dir := newTestStore(t)
	defer cleanupStore(t, dir)
	if _, _, err := s.Add("k", bytes.Repeat([]byte("a"), MaxSize+1), false); err == nil {
		t.Fatal("oversize Add should fail")
	}
}

func TestAddLeavesNoTempFiles(t *testing.T) {
	s, dir := newTestStore(t)
	defer cleanupStore(t, dir)
	if _, _, err := s.Add("k", []byte("v"), false); err != nil {
		t.Fatal(err)
	}
	entries, err := ioutil.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if len(names) != 2 {
		t.Fatalf("entries = %v, want [k k.meta]", names)
	}
	for _, n := range names {
		if n != "k" && n != "k.meta" {
			t.Fatalf("unexpected entry %q", n)
		}
	}
}

func TestGetRejectsWrongDirPerm(t *testing.T) {
	s, dir := newTestStore(t)
	defer cleanupStore(t, dir)
	if _, _, err := s.Add("k", []byte("v"), false); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0700)
	if _, err := s.Get("k"); err == nil || !strings.Contains(err.Error(), "0700") {
		t.Fatalf("Get with 0755 dir error = %v, want a 0700 complaint", err)
	}
}

func TestGetRejectsWrongFilePerm(t *testing.T) {
	s, dir := newTestStore(t)
	defer cleanupStore(t, dir)
	path, _, err := s.Add("k", []byte("v"), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(path, 0600)
	if _, err := s.Get("k"); err == nil || !strings.Contains(err.Error(), "0600") {
		t.Fatalf("Get with 0644 file error = %v, want a 0600 complaint", err)
	}
}

func TestGetRejectsSymlinkFile(t *testing.T) {
	s, dir := newTestStore(t)
	defer cleanupStore(t, dir)
	outside := filepath.Join(dir, "outside")
	if err := ioutil.WriteFile(outside, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	link := s.Path("k")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get("k"); err == nil || !strings.Contains(err.Error(), "符号链接") {
		t.Fatalf("Get symlink error = %v, want symlink rejection", err)
	}
	if err := s.Del("k", false); err == nil || !strings.Contains(err.Error(), "符号链接") {
		t.Fatalf("Del symlink error = %v, want symlink rejection", err)
	}
}

func TestStoreRejectsSymlinkDir(t *testing.T) {
	base := tempDir(t)
	defer os.RemoveAll(base)
	real := filepath.Join(base, "real")
	if err := os.Mkdir(real, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	s := New(link)
	if _, _, err := s.Add("k", []byte("v"), false); err == nil || !strings.Contains(err.Error(), "符号链接") {
		t.Fatalf("Add via symlink dir error = %v, want rejection", err)
	}
	if _, err := s.Get("k"); err == nil || !strings.Contains(err.Error(), "符号链接") {
		t.Fatalf("Get via symlink dir error = %v, want rejection", err)
	}
}

func TestAncestorWorldWritableRejected(t *testing.T) {
	base := tempDir(t)
	defer os.RemoveAll(base)
	parent := filepath.Join(base, "parent")
	store := filepath.Join(parent, "store")
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(store, 0700); err != nil {
		t.Fatal(err)
	}
	s := New(store)
	if _, _, err := s.Add("k", []byte("v"), false); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(parent, 0777); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(parent, 0700)
	if _, err := s.Get("k"); err == nil || !strings.Contains(err.Error(), "可写") {
		t.Fatalf("Get with world-writable ancestor error = %v, want rejection", err)
	}
}

func TestHardlinkRejected(t *testing.T) {
	s, dir := newTestStore(t)
	defer cleanupStore(t, dir)
	path, _, err := s.Add("k", []byte("v"), false)
	if err != nil {
		t.Fatal(err)
	}
	link := s.Path("k2")
	if err := os.Link(path, link); err != nil {
		t.Fatalf("hardlink: %v", err)
	}
	defer os.Remove(link)
	if _, err := s.Get("k"); err == nil || !strings.Contains(err.Error(), "硬链接") {
		t.Fatalf("Get hardlinked file error = %v, want nlink rejection", err)
	}
}

func TestCheckDirPerm(t *testing.T) {
	cases := []struct {
		perm  os.FileMode
		owner uint32
		euid  uint32
		ok    bool
	}{
		{0700, 1000, 1000, true},
		{0700, 1001, 1000, false},
		{0755, 1000, 1000, false},
		{0700, 1001, 0, true}, // root is trusted
	}
	for _, c := range cases {
		err := checkDirPerm(c.perm, c.owner, c.euid)
		if (err == nil) != c.ok {
			t.Errorf("checkDirPerm(%04o,%d,%d) = %v, want ok=%v", c.perm, c.owner, c.euid, err, c.ok)
		}
	}
}

func TestCheckFilePerm(t *testing.T) {
	cases := []struct {
		perm    os.FileMode
		owner   uint32
		euid    uint32
		nlink   uint64
		regular bool
		ok      bool
	}{
		{0600, 1000, 1000, 1, true, true},
		{0644, 1000, 1000, 1, true, false},
		{0600, 1001, 1000, 1, true, false},
		{0600, 1001, 0, 1, true, true}, // root is trusted
		{0600, 1000, 1000, 2, true, false},
		{0600, 1000, 1000, 1, false, false},
	}
	for i, c := range cases {
		err := checkFilePerm(c.perm, c.owner, c.euid, c.nlink, c.regular)
		if (err == nil) != c.ok {
			t.Errorf("case %d: checkFilePerm = %v, want ok=%v", i, err, c.ok)
		}
	}
}

func TestEnsureDir(t *testing.T) {
	base := tempDir(t)
	defer os.RemoveAll(base)
	dir := filepath.Join(base, "secret")
	if err := EnsureDir(dir, ""); err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}
	fi, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0700 {
		t.Fatalf("mode = %04o, want 0700", fi.Mode().Perm())
	}
}

func TestDelRejectsWrongFilePerm(t *testing.T) {
	s, dir := newTestStore(t)
	defer cleanupStore(t, dir)
	path, _, err := s.Add("k", []byte("v"), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if err := s.Del("k", false); err == nil || !strings.Contains(err.Error(), "0600") {
		t.Fatalf("Del with 0644 file error = %v, want a 0600 complaint", err)
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.Del("k", false); err != nil {
		t.Fatalf("Del after restoring 0600: %v", err)
	}
}
