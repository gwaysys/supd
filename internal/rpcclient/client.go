package rpcclient

import "context"

type RPCClient struct {
	serverurl string
	verbose   bool

	client Client
	ctx    context.Context
}

// NewRPCClient builds a unix-socket-only RPC client. It returns an error for
// any serverurl whose scheme is not "unix" (see NewClient).
func NewRPCClient(serverurl string, verbose bool) (*RPCClient, error) {
	client, err := NewClient(serverurl)
	if err != nil {
		return nil, err
	}
	return &RPCClient{serverurl: serverurl, verbose: verbose, client: client, ctx: context.TODO()}, nil
}

func (r *RPCClient) call(srvName string, in, ret interface{}) error {
	return r.client.Call(r.ctx, srvName, in, ret)
}

// Url returns the configured unix socket URL (e.g. unix:///var/supd/supd.sock).
func (r *RPCClient) Url() string {
	return r.serverurl
}

// Close releases the underlying unix-socket connection, if any.
func (r *RPCClient) Close() error {
	return r.client.Close()
}
