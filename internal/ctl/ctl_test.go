package ctl

import (
	"strings"
	"testing"
)

func TestRenderProgramIni(t *testing.T) {
	got := RenderProgramIni("myapp", "alice", "/opt/myapp", "/opt/myapp/bin --flag")
	if len(got) == 0 {
		t.Fatal("RenderProgramIni returned empty")
	}
	for _, want := range []string{
		"[program:myapp]",
		"user=alice",
		"directory=/opt/myapp",
		"command=/opt/myapp/bin --flag",
		"stdout_logfile=$PRJ_ROOT/var/log/myapp.logfile.stdout",
		"stderr_logfile_maxbytes=10MB",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("RenderProgramIni output missing %q\n---\n%s", want, got)
		}
	}
	// Substitution correctness: program name should appear in stdout_logfile
	// and stderr_logfile paths.
	if strings.Count(got, "myapp.logfile.stdout") != 2 {
		t.Errorf("expected stdout_logfile path to interpolate appName twice, got %q", got)
	}
}
func TestValidateServerURLAcceptsUnix(t *testing.T) {
	for _, url := range []string{
		"unix:///var/supd/supd.sock",
		"unix://dev/supd.sock",
	} {
		if err := validateServerURL(url); err != nil {
			t.Errorf("validateServerURL(%q) = %v, want nil", url, err)
		}
	}
}

func TestValidateServerURLRejectsHTTP(t *testing.T) {
	err := validateServerURL("http://127.0.0.1:9002")
	if err == nil {
		t.Fatal("validateServerURL must reject http:// URLs")
	}
	if !strings.Contains(err.Error(), "仅支持 unix socket") {
		t.Fatalf("error should mention 仅支持 unix socket, got: %v", err)
	}
}

func TestValidateServerURLRejectsOtherSchemes(t *testing.T) {
	for _, url := range []string{
		"tcp://127.0.0.1:9002",
		"https://127.0.0.1:9002",
		"unix://",
		"",
	} {
		if err := validateServerURL(url); err == nil {
			t.Errorf("validateServerURL(%q) should be rejected", url)
		}
	}
}
