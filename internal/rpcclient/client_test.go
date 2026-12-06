package rpcclient

import "testing"

func TestNewClientRejectsNonUnixSchemes(t *testing.T) {
	for _, addr := range []string{
		"http://127.0.0.1:9002",
		"https://127.0.0.1:9002",
		"tcp://127.0.0.1:9002",
	} {
		if _, err := NewClient(addr); err == nil {
			t.Errorf("NewClient(%q) should be rejected", addr)
		}
	}
}

func TestNewClientAcceptsUnixSocket(t *testing.T) {
	c, err := NewClient("unix:///var/supd/supd.sock")
	if err != nil {
		t.Fatalf("NewClient(unix): %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestNewRPCClientRejectsHTTP(t *testing.T) {
	if _, err := NewRPCClient("http://127.0.0.1:9002", false); err == nil {
		t.Fatal("NewRPCClient must reject http:// URLs")
	}
}

func TestUnixClientSocketPath(t *testing.T) {
	c, err := NewClient("unix:///var/supd/supd.sock")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	rc, ok := c.(*rpcClient)
	if !ok {
		t.Fatalf("unexpected client type %T", c)
	}
	if got := rc.socketPath(); got != "/var/supd/supd.sock" {
		t.Fatalf("socketPath = %q, want %q", got, "/var/supd/supd.sock")
	}
}
