package webtransportgo

import (
	"context"
	"crypto/tls"
	"net"

	"github.com/qumo-dev/gomoqt/transport"
)

var _ transport.StreamConn = (*fakeStreamConn)(nil)

// fakeStreamConn is a zero-configuration stub connection: every stream
// operation reports no stream and no error. It is not a quicConnProvider.
type fakeStreamConn struct{}

func (m *fakeStreamConn) AcceptStream(ctx context.Context) (transport.Stream, error) {
	return nil, nil
}

func (m *fakeStreamConn) AcceptUniStream(ctx context.Context) (transport.ReceiveStream, error) {
	return nil, nil
}

func (m *fakeStreamConn) CloseWithError(code transport.ConnErrorCode, msg string) error {
	return nil
}

func (m *fakeStreamConn) Context() context.Context {
	return context.Background()
}

func (m *fakeStreamConn) LocalAddr() net.Addr {
	return &net.TCPAddr{}
}

func (m *fakeStreamConn) OpenStream() (transport.Stream, error) {
	return nil, nil
}

func (m *fakeStreamConn) OpenStreamSync(ctx context.Context) (transport.Stream, error) {
	return nil, nil
}

func (m *fakeStreamConn) OpenUniStream() (transport.SendStream, error) {
	return nil, nil
}

func (m *fakeStreamConn) OpenUniStreamSync(ctx context.Context) (transport.SendStream, error) {
	return nil, nil
}

func (m *fakeStreamConn) RemoteAddr() net.Addr {
	return &net.TCPAddr{}
}

func (m *fakeStreamConn) TLS() *tls.ConnectionState {
	return nil
}
