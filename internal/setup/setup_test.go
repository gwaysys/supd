package setup

import (
	"io/ioutil"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// --- go1.10 兼容测试助手 ---
// t.TempDir/t.Setenv/os.WriteFile 分别需要 go1.15/1.17/1.16，这里用 ioutil 等价实现。

func tempDir(t *testing.T) string {
	t.Helper()
	dir, err := ioutil.TempDir("", "supd-test-")
	if err != nil {
		t.Fatalf("TempDir: %v", err)
	}
	return dir
}

func writeFile(name string, data []byte, perm os.FileMode) error {
	return ioutil.WriteFile(name, data, perm)
}

// setenv 设置环境变量，返回的函数用于恢复原值（替代 t.Setenv）。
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

func TestSupcScriptLiteral(t *testing.T) {
	want := "#/bin/sh\n\nsupd ctl \"$@\"\n"
	if supcScript != want {
		t.Fatalf("supcScript mismatch:\n got %q\nwant %q", supcScript, want)
	}
	if len(supcScript) != 24 {
		t.Fatalf("supcScript length = %d, want 24 (no embedded sudo)", len(supcScript))
	}
	if strings.Contains(supcScript, "sudo") {
		t.Fatalf("supcScript must not embed sudo: %q", supcScript)
	}
}

func TestSupdIniLiteral(t *testing.T) {
	if len(supdIni) != 537 {
		t.Fatalf("supdIni length = %d, want 537", len(supdIni))
	}
	if strings.Contains(supdIni, "\n[inet_http_server]") {
		t.Fatal("supdIni must not configure an [inet_http_server] TCP listener")
	}
	if !strings.Contains(supdIni, "serverurl=unix:///var/supd/supd.sock") {
		t.Fatal("supdIni must point supervisorctl at the unix socket")
	}
}

func TestSetupEnvKind(t *testing.T) {
	got := envKind()
	switch got {
	case "darwin", "systemd", "":
		// expected
	default:
		t.Fatalf("unexpected envKind() = %q", got)
	}
}

func TestSetupHandlersRegistration(t *testing.T) {
	// The current build must register exactly one init-system handler
	// (linux -> systemd, darwin -> darwin). Windows / other builds have none.
	h := HandlerForTest()
	switch envKind() {
	case "systemd":
		if _, ok := h["systemd"]; !ok {
			t.Fatalf("expected handlers[\"systemd\"] to be registered on linux")
		}
		if _, ok := h["darwin"]; ok {
			t.Fatalf("handlers[\"darwin\"] must NOT be registered on linux builds")
		}
	case "darwin":
		if _, ok := h["darwin"]; !ok {
			t.Fatalf("expected handlers[\"darwin\"] to be registered on darwin")
		}
		if _, ok := h["systemd"]; ok {
			t.Fatalf("handlers[\"systemd\"] must NOT be registered on darwin builds")
		}
	default:
		if len(h) != 0 {
			t.Fatalf("expected zero handlers on unsupported platforms, got %d entries", len(h))
		}
	}
}

func TestLocateSourceBinaryOverride(t *testing.T) {
	dir := tempDir(t)
	defer os.RemoveAll(dir)
	bin := filepath.Join(dir, "fake-supd")
	if err := writeFile(bin, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	defer setenv(sourceEnvName, bin)()

	got, err := locateSourceBinary()
	if err != nil {
		t.Fatalf("locateSourceBinary: %v", err)
	}
	if got != bin {
		t.Fatalf("locateSourceBinary = %q, want %q", got, bin)
	}
}

func TestLocateSourceBinaryMissingOverride(t *testing.T) {
	defer setenv(sourceEnvName, "/nonexistent/supd-path-for-test")()
	if _, err := locateSourceBinary(); err == nil {
		t.Fatal("expected error when SUPD_SETUP_SOURCE points at a missing file")
	}
}

func TestTrim(t *testing.T) {
	cases := map[string]string{
		"abc\n":      "abc",
		"abc\r\n":    "abc",
		"abc ":       "abc",
		"abc \r\n":   "abc",
		"":           "",
		"a":          "a",
		"\n\r\n \r ": "",
	}
	for in, want := range cases {
		if got := trim(in); got != want {
			t.Errorf("trim(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPlanElevation(t *testing.T) {
	none := func(string) (string, error) { return "", os.ErrNotExist }
	has := func(string) (string, error) { return "/usr/bin/pkexec", nil }

	if p := planElevation(0, false, none); p.kind != elevRun {
		t.Fatalf("root: kind=%q want %q", p.kind, elevRun)
	}
	if p := planElevation(1000, false, has); p.kind != elevPkexec || p.path != "/usr/bin/pkexec" {
		t.Fatalf("non-root with pkexec: %+v", p)
	}
	if p := planElevation(1000, false, none); p.kind != elevDenied {
		t.Fatalf("non-root without pkexec: kind=%q want %q", p.kind, elevDenied)
	}
	if p := planElevation(1000, true, has); p.kind != elevFailed {
		t.Fatalf("re-entered non-root: kind=%q want %q", p.kind, elevFailed)
	}
}

func TestElevationArgs(t *testing.T) {
	env := map[string]string{
		sourceEnvName: "/opt/supd",
		forceEnvName:  "1",
	}
	getenv := func(k string) string { return env[k] }
	args := elevationArgs("/usr/local/bin/supd", "install", "/opt/bin", "/etc/supd", getenv)
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"env " + elevatedEnvName + "=1",
		sourceEnvName + "=/opt/supd",
		forceEnvName + "=1",
		"/usr/local/bin/supd setup install",
		"--bin-path /opt/bin",
		"--etc-path /etc/supd",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("elevationArgs missing %q: %v", want, args)
		}
	}
	if strings.Contains(joined, dryRunEnvName+"=") {
		t.Fatalf("unset dry-run env leaked: %v", args)
	}
}

func TestSetupExecuteUsage(t *testing.T) {
	// When invoked with no positional args, Command.Execute must print the
	// four-line usage and return nil regardless of host state.
	c := &Command{}
	if err := c.Execute(nil); err != nil {
		t.Fatalf("Execute(nil) = %v, want nil", err)
	}
	c.Op = "bogus"
	if err := c.Execute(nil); err != nil {
		t.Fatalf("Execute(Op=bogus) = %v, want nil", err)
	}
	c.Op = ""
	if err := c.Execute([]string{"also-bogus"}); err != nil {
		t.Fatalf("Execute(args=bogus) = %v, want nil", err)
	}
}

func TestSetupExecuteUnsupportedOS(t *testing.T) {
	if envKind() != "" {
		t.Skip("test only meaningful on hosts without systemd/darwin")
	}
	c := &Command{Op: "install"}
	if err := c.Execute(nil); err != nil {
		t.Fatalf("Execute on unsupported OS = %v, want nil", err)
	}
}

func TestResolveInstallPathsDefaults(t *testing.T) {
	c := &Command{}
	c.ResolveInstallPaths()
	if c.BinPath != BinPath {
		t.Errorf("default BinPath = %q, want %q", c.BinPath, BinPath)
	}
	if c.EtcPath != EtcPath {
		t.Errorf("default EtcPath = %q, want %q", c.EtcPath, EtcPath)
	}
}

func TestResolveInstallPathsOverrides(t *testing.T) {
	c := &Command{BinPath: "/opt/supd/bin", EtcPath: "/etc/supd-custom"}
	c.ResolveInstallPaths()
	if c.BinPath != "/opt/supd/bin" {
		t.Errorf("BinPath not preserved: got %q", c.BinPath)
	}
	if c.EtcPath != "/etc/supd-custom" {
		t.Errorf("EtcPath not preserved: got %q", c.EtcPath)
	}
}

func TestNeedsWriteMissing(t *testing.T) {
	dir := tempDir(t)
	defer os.RemoveAll(dir)
	missing := filepath.Join(dir, "nope")
	if !needsWrite(missing) {
		t.Fatalf("needsWrite should return true for a missing path")
	}
}

func TestNeedsWriteNonEmpty(t *testing.T) {
	dir := tempDir(t)
	defer os.RemoveAll(dir)
	p := filepath.Join(dir, "filled")
	if err := writeFile(p, []byte("hi"), 0644); err != nil {
		t.Fatal(err)
	}
	if needsWrite(p) {
		t.Fatalf("needsWrite should return false for a non-empty existing file")
	}
}

func TestNeedsWriteEmpty(t *testing.T) {
	dir := tempDir(t)
	defer os.RemoveAll(dir)
	p := filepath.Join(dir, "empty")
	if err := writeFile(p, nil, 0644); err != nil {
		t.Fatal(err)
	}
	if !needsWrite(p) {
		t.Fatalf("needsWrite should return true for a zero-size existing file")
	}
}

func TestRunExtractDryRun(t *testing.T) {
	dir := tempDir(t)
	defer os.RemoveAll(dir)
	src := filepath.Join(dir, "fake-supd")
	if err := writeFile(src, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	defer setenv(dryRunEnvName, "1")()
	binPath := "/opt/supd-test/bin"

	if err := RunExtract(src, binPath); err != nil {
		t.Fatalf("RunExtract dry-run: %v", err)
	}
}

func TestRunExtractMissingSource(t *testing.T) {
	if err := RunExtract("/no/such/supd", "/tmp/bin"); err == nil {
		t.Fatal("expected error when source binary is missing")
	}
}

func TestSetupExecuteExtractMissingSource(t *testing.T) {
	defer setenv(sourceEnvName, "/no/such/supd-for-extract-test")()
	c := &Command{Op: "extract"}
	if err := c.Execute(nil); err != nil {
		t.Fatalf("Execute(extract) = %v, want nil (missing source must surface as message, not error)", err)
	}
}

func TestDemoIniTplBytes(t *testing.T) {
	// DemoIniTpl must be byte-for-byte identical with the historical
	// cmd/supd/etc/supd/conf.d/demo.ini.tpl file. That on-disk file
	// was removed along with the cmd/ directory; verify against a
	// pinned literal that mirrors its documented byte sequence.
	want := "# rename this tpl to demo.ini for running\n" +
		"[program:demo]\n" +
		"#user=root # run user\n" +
		"#environment=GIN_MODE=\"release\"\n" +
		"#directory= # current run directory\n" +
		"command=ping 163.com # run program\n" +
		"autostart=true\n" +
		"startsecs=3\n" +
		"startretries=3\n" +
		"autorestart=true\n" +
		"exitcodes=0,2\n" +
		"stopsignal=TERM\n" +
		"stopwaitsecs=10\n" +
		"#stopasgroup=true\n" +
		"#killasgroup=true\n" +
		"stdout_logfile=$PRJ_ROOT/var/log/demo.logfile.stdout # if PRJ_ROOT not set, using the root directory\n" +
		"stdout_logfile_maxbytes=1MB\n" +
		"stdout_logfile_backups=10\n" +
		"stderr_logfile=$PRJ_ROOT/var/log/demo.logfile.stderr\n" +
		"stderr_logfile_maxbytes=1MB\n" +
		"stderr_logfile_backups=10\n"
	if want != DemoIniTpl {
		t.Fatalf("DemoIniTpl mismatch (pinned literal %d bytes vs const %d bytes)",
			len(want), len(DemoIniTpl))
	}
}
