package webtransportgo

import (
	quicgo "github.com/quic-go/quic-go"
)

var _ quicConnProvider = (*fakeQUICConnProvider)(nil)

// fakeQUICConnProvider implements both transport.StreamConn and
// quicConnProvider, handing over a nil *quic.Conn: a real one needs a real
// QUIC connection.
type fakeQUICConnProvider struct {
	fakeStreamConn
}

func (f *fakeQUICConnProvider) QUICConn() *quicgo.Conn {
	return nil
}
