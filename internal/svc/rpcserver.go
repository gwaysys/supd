package svc

import (
	"fmt"
	"net"
	"net/rpc"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/gwaylib/errors"
	"github.com/gwaysys/supd/internal/config"

	log "github.com/sirupsen/logrus"
)

const (
	// socketDirPerm is used only when supd has to create the socket directory.
	// An existing directory (e.g. /tmp) is never chmod-ed.
	socketDirPerm  = os.FileMode(0700)
	socketFilePerm = os.FileMode(0600)
)

// RPCServer serves net/rpc over a single unix domain socket.
//
// The historical HTTP server (net/http + ServeMux + basic auth + CONNECT) and
// the optional TCP listener are gone: only `[unix_http_server] file=<path>` is
// honored. Access control is the socket file mode (0600) inside a 0700
// directory.
type RPCServer struct {
	mu        sync.Mutex
	listener  net.Listener
	started   bool
	rpcServer *rpc.Server
}

func NewRPCServer(s *Supervisor) *RPCServer {
	r := rpc.NewServer()
	if err := r.Register(s); err != nil {
		log.Fatal(err)
	}
	return &RPCServer{rpcServer: r}
}

// stop network listening
func (p *RPCServer) Stop() {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.listener != nil {
		log.Info("stop listening on unix socket")
		if err := p.listener.Close(); err != nil {
			log.Warn(errors.As(err))
		}
		p.listener = nil
	}
	p.started = false
}

// StartUnixServer listens on a unix domain socket and serves net/rpc on every
// accepted connection. It returns as soon as the listener is ready; the accept
// loop runs in the background.
//
// The socket directory is created 0700 (when missing) and the socket file is
// chmod-ed to 0600 explicitly, so the access control does not depend on umask.
// The final path and mode are logged at startup.
func (p *RPCServer) StartUnixServer(listenAddr string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.started {
		return nil
	}

	if err := ensureSocketDir(listenAddr); err != nil {
		return errors.As(err, listenAddr)
	}
	if err := removeStaleSocket(listenAddr); err != nil {
		return errors.As(err, listenAddr)
	}

	listener, err := net.Listen("unix", listenAddr)
	if err != nil {
		return errors.As(err, listenAddr)
	}
	if err := os.Chmod(listenAddr, socketFilePerm); err != nil {
		listener.Close()
		return errors.As(err, listenAddr)
	}

	info, err := os.Stat(listenAddr)
	if err != nil {
		listener.Close()
		return errors.As(err, listenAddr)
	}
	log.WithFields(log.Fields{
		"path": listenAddr,
		"perm": fmt.Sprintf("%#o", uint32(info.Mode().Perm())),
	}).Info("RPC listening on unix socket")

	p.listener = listener
	p.started = true
	go p.acceptLoop(listener)
	return nil
}

// ensureSocketDir creates the socket directory as 0700 when it is missing. An
// existing directory is left untouched (never chmod /tmp or a shared path).
func ensureSocketDir(listenAddr string) error {
	dir := filepath.Dir(listenAddr)
	info, err := os.Stat(dir)
	if err == nil {
		if !info.IsDir() {
			return errors.New("socket directory is not a directory").As(dir)
		}
		return nil
	}
	if !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(dir, socketDirPerm); err != nil {
		return err
	}
	// MkdirAll is affected by umask; enforce the final mode explicitly.
	return os.Chmod(dir, socketDirPerm)
}

// removeStaleSocket deletes a leftover socket file, but refuses to steal a
// socket that still has a live listener. This keeps the "already running"
// protection in place even if the higher-level probe is bypassed.
func removeStaleSocket(listenAddr string) error {
	if _, err := os.Stat(listenAddr); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}

	conn, err := net.DialTimeout("unix", listenAddr, time.Second)
	if err == nil {
		conn.Close()
		return errors.New("another instance is already listening on the socket").As(listenAddr)
	}
	return os.Remove(listenAddr)
}

func (p *RPCServer) acceptLoop(listener net.Listener) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			p.mu.Lock()
			started := p.started
			p.mu.Unlock()
			if !started {
				return
			}
			if ne, ok := err.(net.Error); ok && ne.Temporary() {
				log.Warn(errors.As(err))
				time.Sleep(100 * time.Millisecond)
				continue
			}
			log.Warn(errors.As(err))
			return
		}
		go p.rpcServer.ServeConn(conn)
	}
}

// ValidateTransportConfig rejects transports that were removed from supd.
// Keeping this a hard error avoids the historical failure mode where an
// [inet_http_server] section silently opened a TCP port.
func ValidateTransportConfig(c *config.Config) error {
	if c.HasSection("inet_http_server") {
		return errors.New("the [inet_http_server] section is no longer supported: supd only serves RPC over a unix domain socket; remove it and configure [unix_http_server] file=<path> instead")
	}
	return nil
}
