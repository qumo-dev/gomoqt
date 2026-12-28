package moqt

import (
	"sync"

	"github.com/qumo-dev/gomoqt/transport"
)

var _ WebTransportServer = (*fakeWebTransportServer)(nil)

// fakeWebTransportServer is a fake implementation of the WebTransportServer interface.
type fakeWebTransportServer struct {
	mu sync.Mutex

	// serveNotify receives each served connection. Sends are non-blocking.
	serveNotify chan<- transport.StreamConn

	closeCalls int
}

func (m *fakeWebTransportServer) ServeQUICConn(conn transport.StreamConn) error {
	m.mu.Lock()
	notify := m.serveNotify
	m.mu.Unlock()

	if notify != nil {
		select {
		case notify <- conn:
		default:
		}
	}
	return nil
}

// CloseCalls returns how many times Close has been called. Server.Close
// discards the returned error, so this is the only way to observe the call.
func (m *fakeWebTransportServer) CloseCalls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.closeCalls
}

func (m *fakeWebTransportServer) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closeCalls++
	return nil
}
