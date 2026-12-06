package rpcclient

import (
	"context"
	"log"
	"net"
	"net/rpc"
	"net/url"
	"sync"
	"time"

	"github.com/gwaylib/errors"
)

// Client is the RPC client used by `supd ctl`. Only unix domain sockets are
// supported: the HTTP/TCP/TLS transports (and their basic-auth CONNECT
// handshake) were removed on purpose.
type Client interface {
	Close() error
	Call(ctx context.Context, serviceMethod string, args interface{}, reply interface{}) error
}

type rpcClient struct {
	url *url.URL

	mux       sync.Mutex
	connected bool
	client    *rpc.Client
}

// NewClient builds a unix-socket RPC client. Any other scheme (http, https,
// tcp, ...) is rejected so a misconfigured serverurl can never fall back to a
// network transport.
func NewClient(address string) (Client, error) {
	u, err := url.Parse(address)
	if err != nil {
		return nil, errors.As(err, address)
	}
	if u.Scheme != "unix" {
		return nil, errors.New("only unix socket is supported").As(address)
	}
	if u.Path == "" {
		return nil, errors.New("unix socket path is empty").As(address)
	}
	return &rpcClient{url: u}, nil
}

func (rc *rpcClient) Close() error {
	rc.disconn()
	return nil
}

// socketPath returns the filesystem path encoded in a unix:// URL.
// unix:///var/supd/supd.sock parses as Host="" and Path="/var/supd/supd.sock".
func (rc *rpcClient) socketPath() string {
	return rc.url.Host + rc.url.Path
}

func (rc *rpcClient) conn() (*rpc.Client, error) {
	rc.mux.Lock()
	defer rc.mux.Unlock()

	if rc.connected {
		return rc.client, nil
	}

	path := rc.socketPath()
	conn, err := net.DialTimeout("unix", path, 10*time.Second)
	if err != nil {
		return nil, errors.As(err, path)
	}

	rc.client = rpc.NewClient(conn)
	rc.connected = true
	return rc.client, nil
}

func (rc *rpcClient) disconn() {
	rc.mux.Lock()
	defer rc.mux.Unlock()

	if rc.connected {
		rc.connected = false
		go func(c *rpc.Client) { // blocked?
			if err := c.Close(); err != nil {
				log.Println("disconn: c.Close", err)
			}
		}(rc.client)
	}
}

var (
	ErrCallCanceled = errors.New("ctx canceled")
)

func (rc *rpcClient) call(ctx context.Context, method string, args interface{}, reply interface{}) error {
	client, err := rc.conn()
	if err != nil {
		return err
	}

	select {
	case call := <-client.Go(method, args, reply, make(chan *rpc.Call, 1)).Done:
		return errors.As(call.Error)
	case <-ctx.Done():
		return ErrCallCanceled
	}
}

const (
	ReConnSleepTime = 2 * time.Second
)

func (rc *rpcClient) Call(ctx context.Context, method string, args interface{}, reply interface{}) error {
	if err := rc.call(ctx, method, args, reply); err != nil {
		if _, ok := err.(rpc.ServerError); ok {
			// retry if the error is by a connection.
			rc.disconn()
			time.Sleep(ReConnSleepTime)
			return errors.As(rc.call(ctx, method, args, reply))
		}
		return errors.As(err)
	}
	return nil
}
