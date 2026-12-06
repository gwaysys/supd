package svc

import (
	"io/ioutil"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gwaysys/supd/internal/config"
)

func tempConfigFile(t *testing.T, body string) (string, func()) {
	t.Helper()
	dir, err := ioutil.TempDir("", "supd-svc-")
	if err != nil {
		t.Fatalf("TempDir: %v", err)
	}
	path := filepath.Join(dir, "supd.ini")
	if err := ioutil.WriteFile(path, []byte(body), 0600); err != nil {
		os.RemoveAll(dir)
		t.Fatalf("WriteFile: %v", err)
	}
	return path, func() { os.RemoveAll(dir) }
}

func loadTestConfig(t *testing.T, body string) (*config.Config, func()) {
	t.Helper()
	path, cleanup := tempConfigFile(t, body)
	c := config.NewConfig(path)
	if _, err := c.Load(); err != nil {
		cleanup()
		t.Fatalf("Load: %v", err)
	}
	return c, cleanup
}

func TestValidateTransportConfigRejectsInetHTTPServer(t *testing.T) {
	c, cleanup := loadTestConfig(t, "[inet_http_server]\nport=127.0.0.1:9002\n")
	defer cleanup()

	err := ValidateTransportConfig(c)
	if err == nil {
		t.Fatal("expected [inet_http_server] to be rejected")
	}
	if !strings.Contains(err.Error(), "inet_http_server") {
		t.Fatalf("error should mention inet_http_server, got: %v", err)
	}
}

func TestValidateTransportConfigAllowsUnixSocket(t *testing.T) {
	c, cleanup := loadTestConfig(t, "[unix_http_server]\nfile=/var/supd/supd.sock\n")
	defer cleanup()

	if err := ValidateTransportConfig(c); err != nil {
		t.Fatalf("unix-only config must be accepted, got: %v", err)
	}
}

func TestHasSectionIsCaseInsensitive(t *testing.T) {
	c, cleanup := loadTestConfig(t, "[INET_HTTP_SERVER]\nport=127.0.0.1:9002\n")
	defer cleanup()

	if !c.HasSection("inet_http_server") {
		t.Fatal("HasSection must match case-insensitively")
	}
}

func TestStartUnixServerPermissions(t *testing.T) {
	root, err := ioutil.TempDir("", "supd-sock-")
	if err != nil {
		t.Fatalf("TempDir: %v", err)
	}
	defer os.RemoveAll(root)

	sock := filepath.Join(root, "nested", "supd.sock")
	srv := NewRPCServer(NewSupervisor(filepath.Join(root, "supd.ini")))
	defer srv.Stop()
	if err := srv.StartUnixServer(sock); err != nil {
		t.Fatalf("StartUnixServer: %v", err)
	}

	dirInfo, err := os.Stat(filepath.Dir(sock))
	if err != nil {
		t.Fatalf("Stat dir: %v", err)
	}
	if perm := dirInfo.Mode().Perm(); perm != socketDirPerm {
		t.Fatalf("socket dir mode = %#o, want %#o", uint32(perm), uint32(socketDirPerm))
	}

	sockInfo, err := os.Stat(sock)
	if err != nil {
		t.Fatalf("Stat socket: %v", err)
	}
	if perm := sockInfo.Mode().Perm(); perm != socketFilePerm {
		t.Fatalf("socket file mode = %#o, want %#o", uint32(perm), uint32(socketFilePerm))
	}
}

func TestStartUnixServerRejectsLiveSocket(t *testing.T) {
	root, err := ioutil.TempDir("", "supd-sock-")
	if err != nil {
		t.Fatalf("TempDir: %v", err)
	}
	defer os.RemoveAll(root)

	sock := filepath.Join(root, "supd.sock")
	first := NewRPCServer(NewSupervisor(filepath.Join(root, "first.ini")))
	defer first.Stop()
	if err := first.StartUnixServer(sock); err != nil {
		t.Fatalf("first StartUnixServer: %v", err)
	}

	second := NewRPCServer(NewSupervisor(filepath.Join(root, "second.ini")))
	defer second.Stop()
	if err := second.StartUnixServer(sock); err == nil {
		t.Fatal("expected a second listener on a live socket to be rejected")
	}
}
