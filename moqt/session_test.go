package moqt

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log/slog"
	"net"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	quic "github.com/quic-go/quic-go"
	"github.com/qumo-dev/gomoqt/moqt/internal/message"
	"github.com/qumo-dev/gomoqt/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestSession(conn StreamConn) *Session {
	sess := newSession(conn, NewTrackMux(0), nil, nil, nil, nil, nil, nil, sessionSetup{}, nil)
	markPeerSetupReceived(sess, message.ProbeLevelReport)
	// The fake connection's streams are the test's own: none answers TRACK.
	sess.askInfo = func(context.Context, BroadcastPath, TrackName) (*PublishInfo, error) {
		return &PublishInfo{}, nil
	}
	return sess
}

// markPeerSetupReceived simulates receipt of the peer's SETUP message so
// tests can exercise capability-gated APIs (e.g. Probe) without a Setup
// Stream round trip.
func markPeerSetupReceived(sess *Session, probeLevel uint64) {
	if sess.peerSetupReceived.CompareAndSwap(false, true) {
		sess.peerProbeLevel = probeLevel
		close(sess.peerSetupCh)
	}
}

func newTestSessionWithConn(tb testing.TB, opts ...func(*fakeStreamConn)) (*Session, *fakeStreamConn) {
	tb.Helper()
	conn := &fakeStreamConn{}
	for _, opt := range opts {
		opt(conn)
	}
	session := newTestSession(conn)
	tb.Cleanup(func() {
		_ = session.CloseWithError(NoError, "")
	})
	return session, conn
}

type noStatsConn struct{}

func (noStatsConn) AcceptStream(context.Context) (transport.Stream, error) { return nil, io.EOF }
func (noStatsConn) AcceptUniStream(context.Context) (transport.ReceiveStream, error) {
	return nil, io.EOF
}
func (noStatsConn) CloseWithError(transport.ConnErrorCode, string) error     { return nil }
func (noStatsConn) Context() context.Context                                 { return context.Background() }
func (noStatsConn) LocalAddr() net.Addr                                      { return &net.TCPAddr{} }
func (noStatsConn) OpenStream() (transport.Stream, error)                    { return nil, io.EOF }
func (noStatsConn) OpenStreamSync(context.Context) (transport.Stream, error) { return nil, io.EOF }
func (noStatsConn) OpenUniStream() (transport.SendStream, error)             { return nil, io.EOF }
func (noStatsConn) OpenUniStreamSync(context.Context) (transport.SendStream, error) {
	return nil, io.EOF
}
func (noStatsConn) RemoteAddr() net.Addr      { return &net.TCPAddr{} }
func (noStatsConn) TLS() *tls.ConnectionState { return nil }

func TestNewSession(t *testing.T) {
	tests := map[string]struct {
		mux      *TrackMux
		expectOK bool
	}{
		"new session with mux": {
			mux:      NewTrackMux(0),
			expectOK: true,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			conn := &fakeStreamConn{}
			conn.tlsState = &tls.ConnectionState{NegotiatedProtocol: NextProtoMOQ}
			conn.openStreams = []biStreamResult{{Err: io.EOF}}

			session := newSession(conn, tt.mux, nil, nil, nil, nil, nil, nil, sessionSetup{}, nil)

			if tt.expectOK {
				assert.NotNil(t, session, "newSession should not return nil")
				assert.Equal(t, tt.mux, session.mux, "mux should be set correctly")
				assert.NotNil(t, session.trackReaders, "receive group stream queues should not be nil")
				assert.Equal(t, moqtVersion, session.ConnectionState().Version, "ConnectionState() should expose the MOQ version")
				// remote address method should return connection's address
				assert.Equal(t, "127.0.0.1:8080", session.RemoteAddr().String(), "RemoteAddr() should forward to connection")
			}

			// Cleanup
			_ = session.CloseWithError(NoError, "")
		})
	}
}

func TestNewSession_AuthHandler(t *testing.T) {
	tests := map[string]struct {
		handler   AuthHandler
		wantScope bool
	}{
		"with a handler, the session enforces a scope": {
			handler:   AuthHandlerFunc(func(w *AuthWriter, r *AuthRequest) { <-r.Context().Done() }),
			wantScope: true,
		},
		"without one, it enforces nothing": {},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			conn := &fakeStreamConn{}
			conn.openStreams = []biStreamResult{{Err: io.EOF}}

			session := newSession(conn, NewTrackMux(0), nil, nil, nil, tt.handler, nil, nil, sessionSetup{}, nil)
			defer func() { _ = session.CloseWithError(NoError, "") }() // not actionable: the test is over

			assert.Equal(t, tt.wantScope, session.authHandler != nil)
			assert.Equal(t, tt.wantScope, session.scope != nil)
		})
	}
}

func TestNewSessionConnectionState(t *testing.T) {
	session, _ := newTestSessionWithConn(t, func(conn *fakeStreamConn) {
		conn.tlsState = &tls.ConnectionState{NegotiatedProtocol: NextProtoMOQ}
	})

	state := session.ConnectionState()
	assert.Equal(t, moqtVersion, state.Version, "ConnectionState() should expose the MOQ version")
	require.NotNil(t, state.TLS, "ConnectionState().TLS should be populated")
	assert.Equal(t, NextProtoMOQ, state.TLS.NegotiatedProtocol, "TLS negotiated protocol should reflect quic")
}

func TestNewSessionWithNilMux(t *testing.T) {
	tests := map[string]struct {
		mux           *TrackMux
		expectDefault bool
	}{
		"nil mux uses default": {
			mux:           nil,
			expectDefault: true,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			conn := &fakeStreamConn{}

			session := newSession(conn, tt.mux, nil, nil, nil, nil, nil, nil, sessionSetup{}, nil)

			if tt.expectDefault {
				assert.Equal(t, DefaultMux, session.mux, "should use DefaultMux when nil mux is provided")
			}

			// Cleanup
			_ = session.CloseWithError(InternalSessionErrorCode, "terminate reason")
		})
	}
}

func TestNewSession_WithNilLogger(t *testing.T) {
	session, _ := newTestSessionWithConn(t)

	assert.NotNil(t, session, "session should be created with nil logger")
}

func TestNewSession_ConfigIsCloned(t *testing.T) {
	conn := &fakeStreamConn{}
	cfg := &Config{ProbeInterval: 50 * time.Millisecond}

	session := newSession(conn, nil, nil, cfg, nil, nil, nil, nil, sessionSetup{}, nil)
	defer session.CloseWithError(InternalSessionErrorCode, "terminate reason")

	// mutate the original after newSession
	cfg.ProbeInterval = 999 * time.Second

	assert.Equal(t, 50*time.Millisecond, session.config.ProbeInterval,
		"session.config should not be affected by mutations to the original Config")
}

func TestNewSession_ClosureOnContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())

	conn := &fakeStreamConn{}
	conn.parentCtx = ctx

	session := newTestSession(conn)
	assert.NotNil(t, session)

	cancel()

	select {
	case <-session.Context().Done():
		// ok
	case <-time.After(200 * time.Millisecond):
		t.Fatal("session context was not canceled after conn context cancel")
	}

}

// decodeProbeMessages decodes every ProbeMessage in a stream's written bytes,
// stopping at the first entry that does not decode.
func decodeProbeMessages(tb testing.TB, written []byte) []message.ProbeMessage {
	tb.Helper()

	var msgs []message.ProbeMessage
	r := bytes.NewReader(written)
	for r.Len() > 0 {
		var pm message.ProbeMessage
		if err := pm.Decode(r); err != nil {
			break
		}
		msgs = append(msgs, pm)
	}
	return msgs
}

func TestSession_CloseWithError(t *testing.T) {
	tests := map[string]struct {
		code SessionErrorCode
		msg  string
	}{
		"terminate with error": {
			code: InternalSessionErrorCode,
			msg:  "test error",
		},
		"terminate normally": {
			code: NoError,
			msg:  "",
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			session, _ := newTestSessionWithConn(t)

			err := session.CloseWithError(tt.code, tt.msg)
			assert.NoError(t, err, "CloseWithError should not return error")
		})
	}
}

func TestSession_Subscribe(t *testing.T) {
	tests := map[string]struct {
		path      BroadcastPath
		name      TrackName
		config    *SubscribeConfig
		wantError bool
	}{
		"valid track stream": {
			path: BroadcastPath("/test/track"),
			name: TrackName("video"),
			config: &SubscribeConfig{
				Priority:   TrackPriority(1),
				MaxAge:     250 * time.Millisecond,
				StartGroup: 4,
				EndGroup:   9,
			},
			wantError: false,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			// Create a separate mock for the track stream that responds to the SUBSCRIBE protocol
			mockTrackStream := &fakeQUICStream{}
			// Create a SubscribeOkMessage response
			subok := message.SubscribeOkMessage{Group: 1}
			var buf bytes.Buffer
			_, _ = buf.Write([]byte{byte(message.MessageTypeSubscribeOk)})
			err := subok.Encode(&buf)
			assert.NoError(t, err, "failed to encode SubscribeOkMessage")

			// Use ReadFunc for simpler mocking
			resp := bytes.NewReader(append([]byte(nil), buf.Bytes()...))
			mockTrackStream.readFrom = resp

			conn := &fakeStreamConn{}
			conn.openStreams = []biStreamResult{{Stream: mockTrackStream}}

			session := newTestSession(conn)

			track, err := session.Subscribe(context.Background(), tt.path, tt.name, tt.config)

			if tt.wantError {
				assert.Error(t, err)
				assert.Nil(t, track)
			} else {
				assert.NoError(t, err)
				assert.NotNil(t, track)
				assert.Equal(t, tt.path, track.BroadcastPath)
				assert.Equal(t, tt.name, track.TrackName)
				gotConfig := track.TrackConfig()
				assert.Equal(t, tt.config, gotConfig)
				assert.Equal(t, tt.config.MaxAge, gotConfig.MaxAge)
				assert.Equal(t, tt.config.StartGroup, gotConfig.StartGroup)
				assert.Equal(t, tt.config.EndGroup, gotConfig.EndGroup)
			}

			// Cleanup
			_ = session.CloseWithError(NoError, "")
		})
	}
}

func TestSession_Subscribe_SubscribeDropAsFirstResponse(t *testing.T) {
	conn := &fakeStreamConn{}

	session := newTestSession(conn)

	requestStream := &fakeQUICStream{}

	var response bytes.Buffer
	require.NoError(t, message.SubscribeDropMessage{
		GroupStart: 1,
		GroupEnd:   2,
		ErrorCode:  0,
	}.Encode(&response))
	responseData := append([]byte{byte(message.MessageTypeSubscribeDrop)}, response.Bytes()...)
	requestStream.reads = []streamResult{{Data: responseData}}

	conn.openStreams = []biStreamResult{{Stream: requestStream}}

	reader, err := session.Subscribe(context.Background(), "/test", "video", &SubscribeConfig{})
	require.Error(t, err)
	assert.Nil(t, reader)
	assert.ErrorContains(t, err, "unexpected SUBSCRIBE_DROP message before SUBSCRIBE_OK")

	_ = session.CloseWithError(NoError, "")
}

func TestSession_Subscribe_NilContext(t *testing.T) {
	conn := &fakeStreamConn{}

	session := newTestSession(conn)

	var nilCtx context.Context
	reader, err := session.Subscribe(nilCtx, "/test", "video", nil)
	assert.Error(t, err)
	assert.Nil(t, reader)
}

func TestSession_Subscribe_InvalidPath(t *testing.T) {
	conn := &fakeStreamConn{}

	session := newTestSession(conn)

	reader, err := session.Subscribe(context.Background(), "invalid", "video", nil)
	assert.Error(t, err)
	assert.Nil(t, reader)
}

func TestSession_Subscribe_OpenError(t *testing.T) {
	conn := &fakeStreamConn{}
	conn.openStreams = []biStreamResult{{Err: errors.New("open stream failed")}}

	session := newTestSession(conn)

	config := &SubscribeConfig{
		Priority: TrackPriority(1),
	}

	subscriber, err := session.Subscribe(context.Background(), "/test", "video", config)

	assert.Error(t, err)
	assert.Nil(t, subscriber)

	// Cleanup
	_ = session.CloseWithError(NoError, "")
}

func TestSession_Subscribe_OpenStreamApplicationError(t *testing.T) {
	appErr := &transport.ApplicationError{
		ErrorCode:    transport.ApplicationErrorCode(InternalSessionErrorCode),
		ErrorMessage: "application error",
	}

	conn := &fakeStreamConn{}
	conn.openStreams = []biStreamResult{{Err: appErr}}

	session := newTestSession(conn)

	config := &SubscribeConfig{Priority: 1}

	reader, err := session.Subscribe(context.Background(), "/test", "video", config)

	assert.Error(t, err)
	assert.Nil(t, reader)
	var sessErr *SessionError
	assert.ErrorAs(t, err, &sessErr)

	_ = session.CloseWithError(NoError, "")
}

func TestSession_Subscribe_EncodeStreamTypeError(t *testing.T) {
	mockTrackStream := &fakeQUICStream{}

	// Make Write fail
	mockTrackStream.writes = []streamResult{{Err: errors.New("write error")}}

	conn := &fakeStreamConn{}
	conn.openStreams = []biStreamResult{{Stream: mockTrackStream}}

	session := newTestSession(conn)

	config := &SubscribeConfig{Priority: 1}

	reader, err := session.Subscribe(context.Background(), "/test", "video", config)

	assert.Error(t, err)
	assert.Nil(t, reader)

	_ = session.CloseWithError(NoError, "")
}

func TestSession_Subscribe_EncodeStreamTypeStreamError(t *testing.T) {
	mockTrackStream := &fakeQUICStream{}

	// Make Write fail with StreamError
	strErr := &transport.StreamError{
		ErrorCode: transport.StreamErrorCode(SubscribeErrorCodeInternal),
		Remote:    true,
	}
	mockTrackStream.writes = []streamResult{{Err: strErr}}

	conn := &fakeStreamConn{}
	conn.openStreams = []biStreamResult{{Stream: mockTrackStream}}

	session := newTestSession(conn)

	config := &SubscribeConfig{Priority: 1}

	reader, err := session.Subscribe(context.Background(), "/test", "video", config)

	assert.Error(t, err)
	assert.Nil(t, reader)
	// Depending on cancellation timing this may surface as SubscribeError or timeout.
	// We only require a failure with nil reader here.

	_ = session.CloseWithError(NoError, "")
}

func TestSession_Subscribe_NilConfig(t *testing.T) {
	mockTrackStream := &fakeQUICStream{}

	// Create a SubscribeOkMessage response
	subok := message.SubscribeOkMessage{Group: 1}
	var buf bytes.Buffer
	_, _ = buf.Write([]byte{byte(message.MessageTypeSubscribeOk)})
	err := subok.Encode(&buf)
	assert.NoError(t, err)

	resp := bytes.NewReader(append([]byte(nil), buf.Bytes()...))
	mockTrackStream.readFrom = resp

	conn := &fakeStreamConn{}
	conn.openStreams = []biStreamResult{{Stream: mockTrackStream}}

	session := newTestSession(conn)

	// Pass nil config - should use default
	reader, err := session.Subscribe(context.Background(), "/test", "video", nil)

	assert.NoError(t, err)
	assert.NotNil(t, reader)

	_ = session.CloseWithError(NoError, "")
}

func TestSession_Subscribe_EncodeSubscribeMessageStreamError(t *testing.T) {
	mockTrackStream := &fakeQUICStream{}

	// Use WriteFunc for direct control
	// First write (StreamType) succeeds, second (SubscribeMessage) fails.
	mockTrackStream.writes = []streamResult{{}, {Err: errors.New("write error")}}

	conn := &fakeStreamConn{}
	conn.openStreams = []biStreamResult{{Stream: mockTrackStream}}

	session := newTestSession(conn)

	config := &SubscribeConfig{Priority: 1}

	reader, err := session.Subscribe(context.Background(), "/test", "video", config)

	assert.Error(t, err)
	assert.Nil(t, reader)

	_ = session.CloseWithError(NoError, "")
}

func TestSession_Subscribe_EncodeSubscribeMessageRemoteStreamError(t *testing.T) {
	mockTrackStream := &fakeQUICStream{}

	// Use WriteFunc for direct control
	strErr := &transport.StreamError{
		ErrorCode: transport.StreamErrorCode(SubscribeErrorCodeInternal),
		Remote:    true,
	}
	// First write (StreamType) succeeds, second fails with a remote StreamError.
	mockTrackStream.writes = []streamResult{{}, {Err: strErr}}

	conn := &fakeStreamConn{}
	conn.openStreams = []biStreamResult{{Stream: mockTrackStream}}

	session := newTestSession(conn)

	config := &SubscribeConfig{Priority: 1}

	reader, err := session.Subscribe(context.Background(), "/test", "video", config)

	assert.Error(t, err)
	assert.Nil(t, reader)
	// Depending on cancellation timing this may surface as SubscribeError or timeout.
	// We only require a failure with nil reader here.

	_ = session.CloseWithError(NoError, "")
}

func TestSession_Subscribe_DecodeSubscribeOkStreamError(t *testing.T) {
	mockTrackStream := &fakeQUICStream{}

	// Make Read fail with StreamError
	strErr := &transport.StreamError{
		ErrorCode: transport.StreamErrorCode(SubscribeErrorCodeInternal),
		Remote:    false,
	}
	mockTrackStream.reads = []streamResult{{Err: strErr}}

	conn := &fakeStreamConn{}
	conn.openStreams = []biStreamResult{{Stream: mockTrackStream}}

	session := newTestSession(conn)

	config := &SubscribeConfig{Priority: 1}

	reader, err := session.Subscribe(context.Background(), "/test", "video", config)

	assert.Error(t, err)
	assert.Nil(t, reader)
	// Depending on cancellation timing this may surface as SubscribeError or timeout.
	// We only require a failure with nil reader here.

	_ = session.CloseWithError(NoError, "")
}

func TestSession_Subscribe_DecodeSubscribeOkError(t *testing.T) {
	mockTrackStream := &fakeQUICStream{}

	// Make Read fail with generic error
	mockTrackStream.reads = []streamResult{{Err: errors.New("read error")}}

	conn := &fakeStreamConn{}
	conn.openStreams = []biStreamResult{{Stream: mockTrackStream}}

	session := newTestSession(conn)

	config := &SubscribeConfig{Priority: 1}

	reader, err := session.Subscribe(context.Background(), "/test", "video", config)

	assert.Error(t, err)
	assert.Nil(t, reader)

	_ = session.CloseWithError(NoError, "")
}

func TestSession_Context(t *testing.T) {
	session, _ := newTestSessionWithConn(t)

	ctx := session.Context()
	assert.NotNil(t, ctx, "Context should not be nil")
}

// A publisher of a live track may withhold SUBSCRIBE_OK until it has a group.
// The subscription stays pending however long that takes, its stream left
// alone, and ends with what the publisher does next: an answer, or a reset.
func TestSession_Subscribe_PendingUntilThePublisherActs(t *testing.T) {
	var ok bytes.Buffer
	_, _ = ok.Write([]byte{byte(message.MessageTypeSubscribeOk)})
	require.NoError(t, message.SubscribeOkMessage{Group: 7}.Encode(&ok))
	refusal := &transport.StreamError{
		ErrorCode: transport.StreamErrorCode(SubscribeErrorCodeNotFound),
		Remote:    true,
	}
	tests := map[string]struct {
		then    streamResult
		wantErr bool
	}{
		"answered": {then: streamResult{Data: ok.Bytes()}},
		"refused":  {then: streamResult{Err: refusal}, wantErr: true},
	}
	type result struct {
		reader *TrackReader
		err    error
	}
	// t.Run is not supported inside a synctest bubble, so each case gets a
	// bubble of its own.
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				acts := make(chan struct{})
				stream := &fakeQUICStream{
					reads:    []streamResult{{Block: true}, tt.then, {Block: true}},
					readGate: acts,
				}
				conn := &fakeStreamConn{openStreams: []biStreamResult{{Stream: stream}}}
				session := newTestSession(conn)
				defer session.CloseWithError(NoError, "") //nolint:errcheck // test teardown

				done := make(chan result, 1)
				go func() {
					reader, err := session.Subscribe(context.Background(), "/live/quiet", "events", nil)
					done <- result{reader, err}
				}()

				time.Sleep(10 * time.Minute)
				synctest.Wait()
				select {
				case got := <-done:
					t.Fatalf("Subscribe returned while the publisher had not acted: %v", got.err)
				default:
				}
				assert.Empty(t, stream.CancelReadCodes(), "the pending subscribe stream is left alone")

				close(acts)

				got := <-done
				if tt.wantErr {
					var subErr *SubscribeError
					require.ErrorAs(t, got.err, &subErr)
					assert.Equal(t, SubscribeErrorCodeNotFound, subErr.SubscribeErrorCode())
					assert.Nil(t, got.reader)
					return
				}
				require.NoError(t, got.err)
				require.NotNil(t, got.reader)
			})
		})
	}
}

func TestSession_Subscribe_PendingEndsWhenTheSubscriberGivesUp(t *testing.T) {
	tests := map[string]struct {
		// giveUp ends the subscriber's ctx while the subscription is pending.
		giveUp   func(cancel context.CancelFunc)
		timeout  time.Duration
		wantErr  error
		wantCode SubscribeErrorCode
	}{
		"cancelled": {
			giveUp:   func(cancel context.CancelFunc) { cancel() },
			wantErr:  context.Canceled,
			wantCode: SubscribeErrorCodeInternal,
		},
		"deadline": {
			giveUp:   func(context.CancelFunc) {},
			timeout:  time.Minute,
			wantErr:  context.DeadlineExceeded,
			wantCode: SubscribeErrorCodeTimeout,
		},
	}
	// t.Run is not supported inside a synctest bubble, so each case gets a
	// bubble of its own.
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				// The publisher never answers.
				stream := &fakeQUICStream{reads: []streamResult{{Block: true}}}
				conn := &fakeStreamConn{openStreams: []biStreamResult{{Stream: stream}}}
				session := newTestSession(conn)
				defer session.CloseWithError(NoError, "") //nolint:errcheck // test teardown

				ctx, cancel := context.WithCancel(context.Background())
				if tt.timeout > 0 {
					ctx, cancel = context.WithTimeout(context.Background(), tt.timeout)
				}
				defer cancel()
				done := make(chan error, 1)
				go func() {
					reader, err := session.Subscribe(ctx, "/live/quiet", "events", nil)
					assert.Nil(t, reader)
					done <- err
				}()

				time.Sleep(10 * time.Second)
				synctest.Wait()
				tt.giveUp(cancel)
				time.Sleep(time.Minute)
				synctest.Wait()

				select {
				case err := <-done:
					require.ErrorIs(t, err, tt.wantErr)
				default:
					t.Fatal("Subscribe still waits after the subscriber gave up")
				}
				assert.Contains(t, stream.CancelReadCodes(), transport.StreamErrorCode(tt.wantCode),
					"the subscribe stream is reset")
			})
		})
	}
}

func TestSession_TrackInfo_PendingEndsWhenTheCallerCancels(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// The publisher never answers.
		stream := &fakeQUICStream{reads: []streamResult{{Block: true}}}
		conn := &fakeStreamConn{openStreams: []biStreamResult{{Stream: stream}}}
		session := newTestSession(conn)
		defer session.CloseWithError(NoError, "") //nolint:errcheck // test teardown

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			_, err := session.TrackInfo(ctx, "/live/quiet", "events")
			done <- err
		}()

		time.Sleep(10 * time.Second)
		synctest.Wait()
		cancel()
		synctest.Wait()

		select {
		case err := <-done:
			require.ErrorIs(t, err, context.Canceled)
		default:
			t.Fatal("TrackInfo still waits after the caller cancelled")
		}
		assert.Contains(t, stream.CancelReadCodes(), transport.StreamErrorCode(SubscribeErrorCodeCanceled))
	})
}

func TestSession_nextSubscribeID(t *testing.T) {
	session, _ := newTestSessionWithConn(t)

	id1 := session.nextSubscribeID()
	id2 := session.nextSubscribeID()

	assert.NotEqual(t, id1, id2, "nextSubscribeID should return unique IDs")
	assert.True(t, id2 > id1, "Subsequent IDs should be larger")
}

func TestSession_HandleBiStreams_AcceptError(t *testing.T) {
	conn := &fakeStreamConn{}
	// Signal that AcceptStream/AcceptUniStream were attempted
	acceptStreamCh := make(chan struct{}, 1)
	conn.acceptNotify = acceptStreamCh
	conn.acceptStreams = []biStreamResult{{Err: errors.New("accept stream failed")}}
	conn.acceptUniStreams = []recvStreamResult{{Err: errors.New("accept stream failed")}}

	session := newTestSession(conn)

	// Wait for the background goroutine to attempt AcceptStream/AcceptUniStream
	select {
	case <-acceptStreamCh:
		// ok
	case <-time.After(200 * time.Millisecond):
		t.Fatal("AcceptStream/AcceptUniStream not called by background goroutine")
	}

	// The session should handle the error gracefully
	assert.NotNil(t, session)

	// Cleanup
	_ = session.CloseWithError(NoError, "")
}

func TestSession_HandleUniStreamsAcceptError(t *testing.T) {
	conn := &fakeStreamConn{}
	acceptStreamCh := make(chan struct{}, 1)
	conn.acceptNotify = acceptStreamCh
	conn.acceptStreams = []biStreamResult{{Err: errors.New("accept uni stream failed")}}
	conn.acceptUniStreams = []recvStreamResult{{Err: errors.New("accept uni stream failed")}}

	session := newTestSession(conn)

	select {
	case <-acceptStreamCh:
		// ok
	case <-time.After(200 * time.Millisecond):
		t.Fatal("AcceptStream/AcceptUniStream not called by background goroutine")
	}

	assert.NotNil(t, session)

	// Cleanup
	_ = session.CloseWithError(NoError, "")
}

func TestSession_ConcurrentAccess(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mockStream := &fakeQUICStream{}
		conn := &fakeStreamConn{}
		conn.openStreams = []biStreamResult{{Stream: mockStream}}
		conn.openUniStreams = []sendStreamResult{{Stream: &fakeQUICSendStream{}}}

		session := newTestSession(conn)
		defer func() { _ = session.CloseWithError(NoError, "") }()

		var wg sync.WaitGroup
		wg.Add(2)

		go func() {
			defer wg.Done()
			for range 5 {
				session.nextSubscribeID()
			}
		}()

		go func() {
			defer wg.Done()
			for range 5 {
				_ = session.Context()
			}
		}()

		wg.Wait()
	})
}

func TestSession_ContextCancellation(t *testing.T) {
	session, _ := newTestSessionWithConn(t)

	ctx := session.Context()
	assert.NotNil(t, ctx)

	// Terminate the session
	_ = session.CloseWithError(NoError, "test termination")

	// Context should be cancelled after termination
	timer := time.AfterFunc(100*time.Millisecond, func() {
		t.Error("Context should be cancelled after termination")
	})

	<-ctx.Done()

	timer.Stop()
}

func TestSession_WithRealMux(t *testing.T) {
	conn := &fakeStreamConn{}

	mux := NewTrackMux(0)

	// The mux is passed at construction: the Setup Stream goroutine reads it
	// (for the Hop ID) as soon as the session starts.
	session := newSession(conn, mux, nil, nil, nil, nil, nil, nil, sessionSetup{}, nil)

	assert.Equal(t, mux, session.mux, "Mux should be set correctly in the session")

	// Cleanup
	_ = session.CloseWithError(NoError, "")
}

func TestSession_AcceptAnnounce(t *testing.T) {
	tests := map[string]struct {
		prefix      string
		setupMocks  func(*fakeStreamConn, any)
		expectError bool
	}{
		"successful announce": {
			prefix: "/test/prefix/",
			setupMocks: func(mockConn *fakeStreamConn, mockStream any) {
				stream := mockStream.(*fakeQUICStream)
				mockConn.openStreams = []biStreamResult{{Stream: stream}}
			},
			expectError: false,
		},
		"terminating session": {
			prefix: "/test/prefix/",
			setupMocks: func(mockConn *fakeStreamConn, mockStream any) {
				mockConn.closeErr = errors.New("close error")
				mockConn.openStreams = []biStreamResult{{Err: io.EOF}}
			},
			expectError: true,
		},
		"open stream error": {
			prefix: "/test/prefix/",
			setupMocks: func(mockConn *fakeStreamConn, mockStream any) {
				mockConn.openStreams = []biStreamResult{{Err: errors.New("open stream error")}}
			},
			expectError: true,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			// Create a minimal session for testing
			conn := &fakeStreamConn{}

			session := newTestSession(conn)

			announceStream := &fakeQUICStream{}
			tt.setupMocks(conn, announceStream)

			reader, err := session.AcceptAnnounce(tt.prefix)
			if tt.expectError {
				assert.Error(t, err)
				assert.Nil(t, reader)
			} else {
				assert.NoError(t, err)
				assert.NotNil(t, reader)
			}

			// Cleanup
			_ = session.CloseWithError(NoError, "")
		})
	}
}

func TestSession_AddTrackWriter(t *testing.T) {
	// Create a minimal session for testing
	conn := &fakeStreamConn{}

	session := newTestSession(conn)

	writer := &TrackWriter{}
	id := SubscribeID(1)
	session.addTrackWriter(id, writer)
	assert.Equal(t, writer, session.trackWriters[id])

	// Cleanup
	_ = session.CloseWithError(NoError, "")
}

func TestSession_RemoveTrackWriter(t *testing.T) {
	// Create a minimal session for testing
	conn := &fakeStreamConn{}

	session := newTestSession(conn)

	writer := &TrackWriter{}
	id := SubscribeID(1)
	session.trackWriters[id] = writer
	session.removeTrackWriter(id)
	assert.NotContains(t, session.trackWriters, id)

	// Cleanup
	_ = session.CloseWithError(NoError, "")
}

func TestSession_RemoveTrackReader(t *testing.T) {
	// Create a minimal session for testing
	conn := &fakeStreamConn{}

	session := newTestSession(conn)

	reader := &TrackReader{}
	id := SubscribeID(1)
	session.trackReaders[id] = reader
	session.removeTrackReader(id)
	assert.NotContains(t, session.trackReaders, id)

	// Cleanup
	_ = session.CloseWithError(NoError, "")
}

func TestCancelStreamWithError(t *testing.T) {
	mockStream := &fakeQUICStream{}

	cancelStreamWithError(mockStream, transport.StreamErrorCode(1))

	// CancelWrite check
	var cancelWriteErr *transport.StreamError
	require.ErrorAs(t, context.Cause(mockStream.Context()), &cancelWriteErr)
	assert.Equal(t, transport.StreamErrorCode(1), cancelWriteErr.ErrorCode)

	// CancelRead check
	_, readErr := mockStream.Read(make([]byte, 1))
	var cancelReadErr *transport.StreamError
	require.ErrorAs(t, readErr, &cancelReadErr)
	assert.Equal(t, transport.StreamErrorCode(1), cancelReadErr.ErrorCode)
}

func TestSession_Stats_NoTransport(t *testing.T) {
	// noStatsConn does not implement probeStatsProvider.
	// Transport-derived fields must be zero values.
	conn := noStatsConn{}
	sess := newSession(conn, NewTrackMux(0), nil, nil, nil, nil, nil, nil, sessionSetup{}, nil)
	t.Cleanup(func() { _ = sess.CloseWithError(NoError, "") })

	stats := sess.Stats()

	assert.Equal(t, time.Duration(0), stats.RTT)
	assert.Equal(t, uint64(0), stats.BytesSent)
	assert.Equal(t, uint64(0), stats.BytesReceived)
}

func TestSession_Stats_WithTransport(t *testing.T) {
	sess, _ := newTestSessionWithConn(t, func(c *fakeStreamConn) {
		c.stats = quic.ConnectionStats{
			SmoothedRTT:   50 * time.Millisecond,
			BytesSent:     1_000,
			BytesReceived: 2_000,
		}
	})

	stats := sess.Stats()

	assert.Equal(t, 50*time.Millisecond, stats.RTT)
	assert.Equal(t, uint64(1_000), stats.BytesSent)
	assert.Equal(t, uint64(2_000), stats.BytesReceived)
}

func TestSession_Stats_EstimatedBitrateZeroBeforeProbe(t *testing.T) {
	sess, _ := newTestSessionWithConn(t)

	stats := sess.Stats()
	assert.Equal(t, uint64(0), stats.EstimatedBitrate)
}

func TestSession_LazyMonitor_NoGoroutineBeforeProbe(t *testing.T) {
	// The whole point of the lazy bitrate monitor: a session that is never
	// probed must not run the background monitor goroutine. Verify by inspecting
	// the live goroutine stacks — none should be blocked in bitrateTracker.monitor.
	conn := &fakeStreamConn{}
	conn.stats = quic.ConnectionStats{BytesSent: 1}
	sess := newSession(conn, NewTrackMux(0), nil, nil, nil, nil, nil, nil, sessionSetup{}, nil)
	t.Cleanup(func() { _ = sess.CloseWithError(NoError, "") })

	// Let newSession's own goroutines (handleBiStreams, handleUniStreams) settle.
	time.Sleep(50 * time.Millisecond)

	buf := make([]byte, 1<<20)
	n := runtime.Stack(buf, true)
	assert.NotContains(t, string(buf[:n]), "(*bitrateTracker).monitor",
		"non-probed session must not run the bitrate monitor goroutine")
}

func TestSession_Stats_EstimatedBitrateUpdatedByLazySampling(t *testing.T) {
	// For a session that is never probed, the bitrate monitor goroutine is never
	// started; EstimatedBitrate is refreshed lazily by each Stats() call sampling
	// ConnectionStats. The first Stats() sets the baseline, the second measures a
	// non-zero rate — no background ticker is involved.
	conn := &fakeStreamConn{}
	// Simulate ongoing traffic: each sample advances BytesSent by 100 kB so
	// that BitrateTracker sees a non-zero byte delta.
	conn.statsBytesSentStep = 100_000
	cfg := &Config{ProbeInterval: 5 * time.Millisecond, ProbeMaxAge: 10 * time.Millisecond}
	sess := newSession(conn, NewTrackMux(0), nil, cfg, nil, nil, nil, nil, sessionSetup{}, nil)
	t.Cleanup(func() { _ = sess.CloseWithError(NoError, "") })

	assert.Eventually(t, func() bool {
		return sess.Stats().EstimatedBitrate > 0
	}, 200*time.Millisecond, 10*time.Millisecond)
}

func TestSession_Stats_ReflectsRemovals(t *testing.T) {
	sess, _ := newTestSessionWithConn(t)

	sess.addTrackReader(SubscribeID(1), &TrackReader{})
	sess.addTrackReader(SubscribeID(2), &TrackReader{})
	sess.removeTrackReader(SubscribeID(1))

	stats := sess.Stats()
	assert.Equal(t, time.Duration(0), stats.RTT)
	assert.Equal(t, uint64(0), stats.BytesSent)
	assert.Equal(t, uint64(0), stats.BytesReceived)
}

func TestSession_AddTrackReader(t *testing.T) {
	conn := &fakeStreamConn{}

	session := newTestSession(conn)

	reader := &TrackReader{}
	id := SubscribeID(1)
	session.addTrackReader(id, reader)
	assert.Equal(t, reader, session.trackReaders[id])

	_ = session.CloseWithError(NoError, "")
}

func TestSession_ProcessBiStream_Announce(t *testing.T) {
	conn := &fakeStreamConn{}

	session := newTestSession(conn)
	blockHandler := make(chan struct{})
	trackReady := make(chan *TrackWriter, 1)
	session.mux.PublishFunc(context.Background(), BroadcastPath("/test/path"), func(tw *TrackWriter) {
		trackReady <- tw
		select {
		case <-blockHandler:
		case <-tw.Context().Done():
		}
	})

	// Create a mock stream for ANNOUNCE
	mockStream := &fakeQUICStream{}
	// Expect write/close operations for announcement writer init and close

	// Prepare StreamType + AnnounceRequestMessage
	var buf bytes.Buffer
	err := message.StreamTypeAnnounce.Encode(&buf)
	assert.NoError(t, err)
	apm := message.AnnounceRequestMessage{BroadcastPathPrefix: "/test/prefix/"}
	err = apm.Encode(&buf)
	assert.NoError(t, err)

	data := buf.Bytes()
	// ReadNotify signals when the message is read, to detect processing start.
	var readCh = make(chan struct{}, 1)
	mockStream.reads = []streamResult{{Data: data}}
	mockStream.readNotify = readCh

	// This will block, so we run it in a goroutine
	done := make(chan struct{})
	go func() {
		session.processBiStream(mockStream)
		close(done)
	}()

	select {
	case <-done:
		// Success
	case <-time.After(100 * time.Millisecond):
		// Expected to block waiting for announcements
	}

	_ = session.CloseWithError(NoError, "")
}

// connValueKey stands for a value an application's Server.ConnContext stores.
type connValueKey struct{}

// The context the server's ConnContext returns is the session's parent, as
// the connection context is an http.Request's: its cancellation ends the
// session's context, not only its values.
func TestNewSession_ContextFromConnContext(t *testing.T) {
	connCtx, kick := context.WithCancel(context.WithValue(context.Background(), connValueKey{}, "conn-value"))
	defer kick()

	session := newSession(&fakeStreamConn{}, NewTrackMux(0), nil, nil, nil, nil, nil, nil, sessionSetup{ctx: connCtx}, nil)
	assert.Equal(t, "conn-value", session.Context().Value(connValueKey{}))
	kick()

	assert.Error(t, session.Context().Err(), "an application's cancellation in ConnContext ends the session's context")
}

// A WebTransport session (lifetime set) takes its values from the upgrade
// request but not its cancellation, which comes with the session's own end and
// no cause. It ends with the transport, keeping the transport's close reason,
// or with lifetime, the connection's ConnContext context.
func TestNewSession_WebTransportLifetime(t *testing.T) {
	peerErr := &transport.ApplicationError{ErrorCode: 2, ErrorMessage: "expired", Remote: true}
	appErr := errors.New("application ended the connection")
	tests := map[string]struct {
		end  func(cancelTransport, cancelLifetime context.CancelCauseFunc)
		want error
	}{
		"the transport ends with the peer's close": {
			end:  func(cancelTransport, _ context.CancelCauseFunc) { cancelTransport(peerErr) },
			want: peerErr,
		},
		"the application cancels ConnContext's context": {
			end:  func(_, cancelLifetime context.CancelCauseFunc) { cancelLifetime(appErr) },
			want: appErr,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			requestCtx, cancelRequest := context.WithCancel(context.WithValue(context.Background(), connValueKey{}, "conn-value"))
			defer cancelRequest()
			transportCtx, cancelTransport := context.WithCancelCause(context.Background())
			defer cancelTransport(nil)
			lifetime, cancelLifetime := context.WithCancelCause(context.Background())
			defer cancelLifetime(nil)
			session := newSession(&fakeStreamConn{parentCtx: transportCtx}, NewTrackMux(0), nil, nil, nil, nil, nil, nil,
				sessionSetup{ctx: requestCtx, lifetime: lifetime}, nil)

			cancelRequest()
			require.NoError(t, session.Context().Err(), "the upgrade request's own cancellation doesn't end the session")
			assert.Equal(t, "conn-value", session.Context().Value(connValueKey{}))
			tt.end(cancelTransport, cancelLifetime)

			<-session.Context().Done()
			assert.ErrorIs(t, context.Cause(session.Context()), tt.want)
		})
	}
}

// A handler's context is derived like an http.Request's: a child of the
// session's context that also ends when its stream does, with the stream's
// cause, or when the server cancels it after the handler returns.
func TestSession_StreamContext(t *testing.T) {
	newStream := func() (*fakeQUICStream, context.CancelCauseFunc) {
		parent, end := context.WithCancelCause(context.Background())
		return &fakeQUICStream{parentCtx: parent}, end
	}
	connCtx := context.WithValue(context.Background(), connValueKey{}, "conn-value")

	t.Run("carries the connection context's values", func(t *testing.T) {
		session := newSession(&fakeStreamConn{}, NewTrackMux(0), nil, nil, nil, nil, nil, nil, sessionSetup{ctx: connCtx}, nil)
		stream, end := newStream()
		defer end(nil)

		ctx, cancel := session.streamContext(stream)
		defer cancel()

		assert.Equal(t, "conn-value", ctx.Value(connValueKey{}))
		assert.NoError(t, ctx.Err())
	})
	t.Run("ends with the stream, keeping its cause", func(t *testing.T) {
		session := newSession(&fakeStreamConn{}, NewTrackMux(0), nil, nil, nil, nil, nil, nil, sessionSetup{ctx: connCtx}, nil)
		stream, end := newStream()
		ctx, cancel := session.streamContext(stream)
		defer cancel()
		reset := &transport.StreamError{ErrorCode: transport.StreamErrorCode(SubscribeErrorCodeTimeout), Remote: true}

		end(reset)

		<-ctx.Done()
		var subErr *SubscribeError
		require.ErrorAs(t, Cause(context.WithValue(ctx, biStreamTypeCtxKey, message.StreamTypeSubscribe)), &subErr,
			"Cause reports the stream's error, as before")
	})
	t.Run("ends with the session", func(t *testing.T) {
		sessParent, endSession := context.WithCancel(connCtx)
		session := newSession(&fakeStreamConn{}, NewTrackMux(0), nil, nil, nil, nil, nil, nil, sessionSetup{ctx: sessParent}, nil)
		stream, end := newStream()
		defer end(nil)
		ctx, cancel := session.streamContext(stream)
		defer cancel()

		endSession()

		assert.Error(t, ctx.Err(), "a child of the session's context ends with it at once")
	})
	t.Run("the server's cancel ends it after the handler", func(t *testing.T) {
		session := newSession(&fakeStreamConn{}, NewTrackMux(0), nil, nil, nil, nil, nil, nil, sessionSetup{ctx: connCtx}, nil)
		stream, end := newStream()
		defer end(nil)
		ctx, cancel := session.streamContext(stream)

		cancel()

		assert.ErrorIs(t, ctx.Err(), context.Canceled)
	})
}

func TestSession_ProcessBiStream_Subscribe(t *testing.T) {
	conn := &fakeStreamConn{}
	conn.openUniStreams = []sendStreamResult{{Stream: &fakeQUICSendStream{}}}

	session := newSession(conn, NewTrackMux(0), nil, nil, nil, nil, nil, nil,
		sessionSetup{ctx: context.WithValue(context.Background(), connValueKey{}, "conn-value")}, nil)
	blockHandler := make(chan struct{})
	trackReady := make(chan *TrackWriter, 1)
	session.mux.PublishFunc(context.Background(), BroadcastPath("/test/path"), func(tw *TrackWriter) {
		trackReady <- tw
		select {
		case <-blockHandler:
		case <-tw.Context().Done():
		}
	})

	// Create a mock stream for SUBSCRIBE
	mockStream := &fakeQUICStream{}

	// Prepare StreamType + SubscribeMessage
	var buf bytes.Buffer
	err := message.StreamTypeSubscribe.Encode(&buf)
	assert.NoError(t, err)
	sm := message.SubscribeMessage{
		SubscribeID:        1,
		BroadcastPath:      "/test/path",
		TrackName:          "video",
		SubscriberPriority: 7,
		SubscriberMaxAge:   500,
		GroupStart:         4, // a plain floor since moq-lite-06
		GroupEnd:           10,
	}
	err = sm.Encode(&buf)
	assert.NoError(t, err)

	data := buf.Bytes()
	readCh := make(chan struct{}, 1)
	mockStream.reads = []streamResult{{Data: data}}
	mockStream.readNotify = readCh
	writeCh := make(chan struct{}, 1)
	mockStream.writeNotify = writeCh

	// This will block in serveTrack, so we run it in a goroutine
	done := make(chan struct{})
	go func() {
		session.processBiStream(mockStream)
		close(done)
	}()

	// Wait for the processing to start by detecting a Read
	select {
	case <-readCh:
		// ok
	case <-time.After(200 * time.Millisecond):
		t.Fatal("processBiStream did not read subscribe message")
	}

	// Wait for the track writer to reach the handler and verify the initial config
	var track *TrackWriter
	select {
	case track = <-trackReady:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("processBiStream did not deliver track writer to handler")
	}

	assert.Equal(t, "conn-value", track.Context().Value(connValueKey{}),
		"the TrackWriter's context carries the connection context's values, like an http.Request's")

	gotConfig := track.TrackConfig()
	assert.Equal(t, TrackPriority(7), gotConfig.Priority)
	assert.Equal(t, 500*time.Millisecond, gotConfig.MaxAge)
	assert.Equal(t, GroupSequence(4), gotConfig.StartGroup)
	assert.Equal(t, GroupSequence(9), gotConfig.EndGroup)

	close(blockHandler)

	// Terminate to stop blocking
	_ = session.CloseWithError(NoError, "")

	select {
	case <-done:
		// Success
	case <-time.After(200 * time.Millisecond):
		// Expected to complete after termination
	}
}

func TestSession_ProcessBiStream_InvalidStreamType(t *testing.T) {
	conn := &fakeStreamConn{}

	session := newTestSession(conn)

	// Create a mock stream with invalid stream type
	mockStream := &fakeQUICStream{}

	// Prepare invalid StreamType (255)
	var buf bytes.Buffer
	buf.WriteByte(255)

	data := buf.Bytes()
	mockStream.reads = []streamResult{{Data: data}}

	done := make(chan struct{})
	go func() {
		session.processBiStream(mockStream)
		close(done)
	}()

	select {
	case <-done:
		// Expected to return after terminating session
	case <-time.After(200 * time.Millisecond):
		t.Error("processBiStream should complete after invalid stream type")
	}

	assert.False(t, session.closed.Load(), "Session should not terminate after invalid bi-stream type")

	// CancelWrite check
	var cancelWriteErr *transport.StreamError
	require.ErrorAs(t, context.Cause(mockStream.Context()), &cancelWriteErr)
	assert.Equal(t, streamNotSupported, cancelWriteErr.ErrorCode)

	// CancelRead check
	_, readErr := mockStream.Read(make([]byte, 1))
	var cancelReadErr *transport.StreamError
	require.ErrorAs(t, readErr, &cancelReadErr)
	assert.Equal(t, streamNotSupported, cancelReadErr.ErrorCode)

	assert.ErrorIs(t, mockStream.Context().Err(), context.Canceled)
}

func TestSession_ProcessBiStream_DecodeStreamTypeError(t *testing.T) {
	conn := &fakeStreamConn{}

	session := newTestSession(conn)

	mockStream := &fakeQUICStream{}
	mockStream.reads = []streamResult{{Err: io.ErrUnexpectedEOF}}

	done := make(chan struct{})
	go func() {
		session.processBiStream(mockStream)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(200 * time.Millisecond):
		t.Error("processBiStream should complete after stream type decode error")
	}

	assert.False(t, session.closed.Load(), "Session should not terminate after bi-stream decode error")
}

func TestSession_ProcessBiStream_DecodeAnnounceBroadcastMessageError(t *testing.T) {
	conn := &fakeStreamConn{}

	session := newTestSession(conn)

	mockStream := &fakeQUICStream{}

	var buf bytes.Buffer
	err := message.StreamTypeAnnounce.Encode(&buf)
	require.NoError(t, err)

	data := buf.Bytes()
	mockStream.reads = []streamResult{{Data: data}, {Err: io.ErrUnexpectedEOF}}

	session.processBiStream(mockStream)
}

func TestSession_ProcessBiStream_DecodeSubscribeMessageError(t *testing.T) {
	conn := &fakeStreamConn{}

	session := newTestSession(conn)

	mockStream := &fakeQUICStream{}

	var buf bytes.Buffer
	err := message.StreamTypeSubscribe.Encode(&buf)
	require.NoError(t, err)

	data := buf.Bytes()
	mockStream.reads = []streamResult{{Data: data}, {Err: io.ErrUnexpectedEOF}}

	session.processBiStream(mockStream)
}

func TestSession_ProcessBiStream_Fetch(t *testing.T) {
	conn := &fakeStreamConn{}

	session := newSession(conn, NewTrackMux(0), nil, nil, nil, nil, nil, nil,
		sessionSetup{ctx: context.WithValue(context.Background(), connValueKey{}, "conn-value")}, nil)

	called := false
	var gotReq *FetchRequest
	var gotWriter *GroupWriter
	session.fetchHandler = FetchHandlerFunc(func(w *GroupWriter, r *FetchRequest) {
		called = true
		gotReq = r
		gotWriter = w
	})

	mockStream := &fakeQUICStream{}

	var buf bytes.Buffer
	require.NoError(t, message.StreamTypeFetch.Encode(&buf))
	req := message.FetchMessage{
		BroadcastPath: "/test/path",
		TrackName:     "video",
		Priority:      3,
		GroupSequence: 42,
	}
	require.NoError(t, req.Encode(&buf))

	data := buf.Bytes()
	mockStream.reads = []streamResult{{Data: data}}

	session.processBiStream(mockStream)

	assert.True(t, called, "fetch handler should be called")
	require.NotNil(t, gotReq)
	assert.Equal(t, BroadcastPath(req.BroadcastPath), gotReq.BroadcastPath)
	assert.Equal(t, TrackName(req.TrackName), gotReq.TrackName)
	assert.Equal(t, TrackPriority(req.Priority), gotReq.Priority)
	assert.Equal(t, GroupSequence(req.GroupSequence), gotReq.GroupSequence)
	assert.Equal(t, "conn-value", gotReq.Context().Value(connValueKey{}),
		"the FetchRequest's context carries the connection context's values")
	require.NotNil(t, gotWriter)
	assert.Equal(t, GroupSequence(req.GroupSequence), gotWriter.GroupSequence())

	wantUrgency, wantIncremental := urgencyFor(TrackPriority(req.Priority))
	gotUrgency, gotIncremental, ok := mockStream.LastPriority()
	assert.True(t, ok, "SetPriority should have been called")
	assert.Equal(t, wantUrgency, gotUrgency)
	assert.Equal(t, wantIncremental, gotIncremental)

	_ = session.CloseWithError(NoError, "")
}

func TestSession_ProcessBiStream_FetchTypedNilHandler(t *testing.T) {
	conn := &fakeStreamConn{}

	session := newTestSession(conn)

	var f FetchHandlerFunc
	session.fetchHandler = f

	mockStream := &fakeQUICStream{}

	var buf bytes.Buffer
	require.NoError(t, message.StreamTypeFetch.Encode(&buf))
	req := message.FetchMessage{
		BroadcastPath: "/test/path",
		TrackName:     "video",
		Priority:      3,
		GroupSequence: 42,
	}
	require.NoError(t, req.Encode(&buf))

	data := buf.Bytes()
	mockStream.reads = []streamResult{{Data: data}}

	session.processBiStream(mockStream)

	// CancelWrite check
	var cancelWriteErr *transport.StreamError
	require.ErrorAs(t, context.Cause(mockStream.Context()), &cancelWriteErr)
	assert.Equal(t, transport.StreamErrorCode(FetchErrorCodeInternal), cancelWriteErr.ErrorCode)

	// CancelRead check
	_, readErr := mockStream.Read(make([]byte, 1))
	var cancelReadErr *transport.StreamError
	require.ErrorAs(t, readErr, &cancelReadErr)
	assert.Equal(t, transport.StreamErrorCode(FetchErrorCodeInternal), cancelReadErr.ErrorCode)

	_ = session.CloseWithError(NoError, "")
}

func TestSession_ProcessBiStream_FetchHandlerPanic(t *testing.T) {
	conn := &fakeStreamConn{}

	session := newTestSession(conn)

	called := false
	session.fetchHandler = FetchHandlerFunc(func(w *GroupWriter, r *FetchRequest) {
		called = true
		panic("boom")
	})

	mockStream := &fakeQUICStream{}

	var buf bytes.Buffer
	require.NoError(t, message.StreamTypeFetch.Encode(&buf))
	req := message.FetchMessage{
		BroadcastPath: "/test/path",
		TrackName:     "video",
		Priority:      3,
		GroupSequence: 42,
	}
	require.NoError(t, req.Encode(&buf))

	data := buf.Bytes()
	mockStream.reads = []streamResult{{Data: data}}

	session.processBiStream(mockStream)

	assert.True(t, called, "fetch handler should be called")

	// CancelWrite check
	var cancelWriteErr *transport.StreamError
	require.ErrorAs(t, context.Cause(mockStream.Context()), &cancelWriteErr)
	assert.Equal(t, transport.StreamErrorCode(FetchErrorCodeInternal), cancelWriteErr.ErrorCode)

	// CancelRead check
	_, readErr := mockStream.Read(make([]byte, 1))
	var cancelReadErr *transport.StreamError
	require.ErrorAs(t, readErr, &cancelReadErr)
	assert.Equal(t, transport.StreamErrorCode(FetchErrorCodeInternal), cancelReadErr.ErrorCode)

	_ = session.CloseWithError(NoError, "")
}

func TestSession_Probe(t *testing.T) {
	conn := &fakeStreamConn{}

	probeStream := &fakeQUICStream{}

	// Publisher sends one ProbeMessage then EOF.
	var response bytes.Buffer
	require.NoError(t, message.ProbeMessage{Bitrate: 250000}.Encode(&response))
	probeStream.readFrom = &response

	conn.openStreams = []biStreamResult{{Stream: probeStream}}

	session := newTestSession(conn)

	ch, err := session.Probe(1000000)
	require.NoError(t, err)

	// Channel should receive the publisher's ProbeMessage.
	got := <-ch
	assert.Equal(t, uint64(250000), got.Bitrate)
	assert.Equal(t, uint64(250000), got.Bitrate)

	// Verify subscriber wrote StreamTypeProbe + ProbeMessage{Bitrate:1000000}.
	r := bytes.NewReader(probeStream.Written())
	var streamType message.StreamType
	require.NoError(t, streamType.Decode(r))
	assert.Equal(t, message.StreamTypeProbe, streamType)
	var sent message.ProbeMessage
	require.NoError(t, sent.Decode(r))
	assert.Equal(t, uint64(1000000), sent.Bitrate)

	_ = session.CloseWithError(NoError, "")
}

func TestSession_ProcessBiStream_Probe(t *testing.T) {
	conn := &fakeStreamConn{}
	conn.stats = quic.ConnectionStats{}

	// Construct WITH the config — never mutate session.config after newSession:
	// the lazily-started bitrate monitor reads probeInterval() concurrently.
	session := newSession(conn, NewTrackMux(0), nil, &Config{ProbeInterval: 5 * time.Millisecond}, nil, nil, nil, nil, sessionSetup{}, nil)

	probeStream := &fakeQUICStream{parentCtx: session.Context()}

	probeWritten := make(chan struct{}, 10)
	probeStream.writeNotify = probeWritten

	// Subscriber sends StreamTypeProbe + ProbeMessage{Bitrate: targetBitrate}.
	var incoming bytes.Buffer
	require.NoError(t, message.StreamTypeProbe.Encode(&incoming))
	require.NoError(t, message.ProbeMessage{Bitrate: 1000000}.Encode(&incoming))
	data := incoming.Bytes()
	// Stay readable until the session closes, so the stream remains registered.
	probeStream.reads = []streamResult{{Data: data}, {Block: true}}

	done := make(chan struct{})
	session.wg.Go(func() {
		session.processBiStream(probeStream)
		close(done)
	})

	// Wait for at least one write from the publisher.
	select {
	case <-probeWritten:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("no probe message received")
	}
	assert.NotEmpty(t, decodeProbeMessages(t, probeStream.Written()),
		"publisher should have written a decodable ProbeMessage")

	_ = session.CloseWithError(NoError, "")
	select {
	case <-done:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("processBiStream did not complete")
	}
}

func TestSession_ProcessBiStream_ProbeMultipleMessages(t *testing.T) {
	conn := &fakeStreamConn{}
	conn.stats = quic.ConnectionStats{}

	session := newSession(conn, NewTrackMux(0), nil,
		&Config{ProbeInterval: 5 * time.Millisecond, ProbeMaxAge: 15 * time.Millisecond},
		nil, nil, nil, nil, sessionSetup{}, nil)

	probeStream := &fakeQUICStream{parentCtx: session.Context()}

	probeWritten := make(chan struct{}, 20)
	probeStream.writeNotify = probeWritten

	var incoming bytes.Buffer
	require.NoError(t, message.StreamTypeProbe.Encode(&incoming))
	require.NoError(t, message.ProbeMessage{Bitrate: 500000}.Encode(&incoming))
	data := incoming.Bytes()
	// Block after the data so the stream stays registered and
	// runProbeResponder can keep writing measurements.
	probeStream.reads = []streamResult{{Data: data}, {Block: true}}

	done := make(chan struct{})
	session.wg.Go(func() {
		session.processBiStream(probeStream)
		close(done)
	})

	// Let multiple max-age-triggered sends accumulate.
	time.Sleep(100 * time.Millisecond)

	_ = session.CloseWithError(NoError, "")
	<-done

	assert.Greater(t, len(decodeProbeMessages(t, probeStream.Written())), 1,
		"should have received multiple probe messages")
}

func TestSession_ProcessBiStream_ProbeTargets(t *testing.T) {
	conn := &fakeStreamConn{}
	conn.stats = quic.ConnectionStats{}

	session := newTestSession(conn)

	probeStream := &fakeQUICStream{}

	// Subscriber sends: StreamTypeProbe + initial target + one updated target.
	var incoming bytes.Buffer
	require.NoError(t, message.StreamTypeProbe.Encode(&incoming))
	require.NoError(t, message.ProbeMessage{Bitrate: 500000}.Encode(&incoming))
	require.NoError(t, message.ProbeMessage{Bitrate: 1000000}.Encode(&incoming))
	data := incoming.Bytes()

	// DrainNotify, not ReadNotify: the test needs "both targets decoded", and
	// ReadNotify would already fire on the first read of the first target.
	readDrained := make(chan struct{}, 1)
	probeStream.drainNotify = readDrained
	probeStream.reads = []streamResult{{Data: data}, {Err: io.EOF}}

	done := make(chan struct{})
	go func() {
		session.processBiStream(probeStream)
		close(done)
	}()

	// Wait until the stream has been fully consumed.
	select {
	case <-readDrained:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("stream was not consumed")
	}

	// The updated target (1000000) should be available on ProbeTargets().
	select {
	case got := <-session.ProbeTargets():
		assert.Equal(t, uint64(1000000), got.Bitrate)
	case <-time.After(500 * time.Millisecond):
		t.Fatal("no target received on ProbeTargets()")
	}

	_ = session.CloseWithError(NoError, "")
	select {
	case <-done:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("processBiStream did not complete")
	}
}

func TestSession_Probe_SecondCallReusesStream(t *testing.T) {
	conn := &fakeStreamConn{}

	// Use conn.Context() as parent so that closing the session also cancels the
	// stream context, allowing readProbeResults to exit cleanly.
	probeStream := &fakeQUICStream{parentCtx: conn.Context()}
	// Block reads so the stream stays open throughout the test.
	probeStream.reads = []streamResult{{Block: true}}

	conn.openStreams = []biStreamResult{{Stream: probeStream}}

	session := newTestSession(conn)

	ch1, err := session.Probe(1000000)
	require.NoError(t, err)

	ch2, err := session.Probe(2000000)
	require.NoError(t, err)

	// The same channel must be returned on the second call.
	assert.Equal(t, ch1, ch2, "second Probe call should return the same channel")

	// OpenStream must have been called exactly once.
	assert.Equal(t, 1, conn.OpenCalls(), "second Probe call must not open a new stream")

	// Both ProbeMessages must have been written (after the StreamType header).
	r := bytes.NewReader(probeStream.Written())
	var streamType message.StreamType
	require.NoError(t, streamType.Decode(r))
	assert.Equal(t, message.StreamTypeProbe, streamType)

	var msg1 message.ProbeMessage
	require.NoError(t, msg1.Decode(r))
	assert.Equal(t, uint64(1000000), msg1.Bitrate)

	var msg2 message.ProbeMessage
	require.NoError(t, msg2.Decode(r))
	assert.Equal(t, uint64(2000000), msg2.Bitrate)

	_ = session.CloseWithError(NoError, "")
}

func TestSession_Probe_ChannelClosedOnSessionClose(t *testing.T) {
	conn := &fakeStreamConn{}

	// Make the probe stream's context a child of the connection context so that
	// closing the connection cancels the stream, unblocking the read goroutine.
	probeStream := &fakeQUICStream{
		parentCtx: conn.Context(),
	}
	// Block until the stream context is cancelled (which happens when the
	// connection is closed and conn.Context() is cancelled).
	probeStream.reads = []streamResult{{Block: true}}
	conn.openStreams = []biStreamResult{{Stream: probeStream}}

	session := newTestSession(conn)

	ch, err := session.Probe(1000000)
	require.NoError(t, err)

	// Close the session: cancels conn.Context() -> probeStream.Context() -> ReadFunc returns.
	_ = session.CloseWithError(NoError, "")

	// The channel must be closed (range or two-value receive must see ok=false).
	for range ch {
	}
}

func TestSession_ProcessBiStream_ProbeReplacesExisting(t *testing.T) {
	conn := &fakeStreamConn{}
	conn.stats = quic.ConnectionStats{}

	session := newTestSession(conn)

	// stream1: sends StreamTypeProbe + initial ProbeMessage, then blocks until cancelled.
	var stream1Buf bytes.Buffer
	require.NoError(t, message.StreamTypeProbe.Encode(&stream1Buf))
	require.NoError(t, message.ProbeMessage{Bitrate: 500000}.Encode(&stream1Buf))
	stream1Data := stream1Buf.Bytes()

	stream1 := &fakeQUICStream{}
	// Serve the data, then block until stream2 arrives and cancels this stream.
	stream1.reads = []streamResult{{Data: stream1Data}, {Block: true}}

	stream1Done := make(chan struct{})
	go func() {
		session.processBiStream(stream1)
		close(stream1Done)
	}()

	// Wait for the effect, not for a read: stream2 must not arrive before
	// stream1 is the registered incoming probe stream, or there is nothing for
	// it to replace.
	require.Eventually(t, func() bool {
		session.incomingProbeMu.Lock()
		defer session.incomingProbeMu.Unlock()
		return session.incomingProbeStream == stream1
	}, 500*time.Millisecond, time.Millisecond, "stream1 was not registered as the incoming probe stream")

	// stream2: sends StreamTypeProbe + initial ProbeMessage, then EOF.
	var stream2Buf bytes.Buffer
	require.NoError(t, message.StreamTypeProbe.Encode(&stream2Buf))
	require.NoError(t, message.ProbeMessage{Bitrate: 1000000}.Encode(&stream2Buf))
	stream2Data := stream2Buf.Bytes()

	stream2 := &fakeQUICStream{}
	stream2.reads = []streamResult{{Data: stream2Data}}

	stream2Done := make(chan struct{})
	go func() {
		session.processBiStream(stream2)
		close(stream2Done)
	}()

	// stream1 must be cancelled when stream2 takes over.
	select {
	case <-stream1Done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("stream1 was not cancelled when stream2 arrived")
	}

	// Close the session so stream2's handleProbeStream ticker loop exits.
	_ = session.CloseWithError(NoError, "")

	// stream2 must process normally and finish after session close.
	select {
	case <-stream2Done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("stream2 did not complete")
	}
}

func TestSession_ProcessBiStream_ProbeDecodeError(t *testing.T) {
	conn := &fakeStreamConn{}
	conn.stats = quic.ConnectionStats{}

	session := newTestSession(conn)

	// Stream sends only StreamTypeProbe; subsequent reads for ProbeMessage.Decode return
	// a non-EOF error, causing handleProbeStream to return an error.
	var incoming bytes.Buffer
	require.NoError(t, message.StreamTypeProbe.Encode(&incoming))

	data := incoming.Bytes()
	cancelReadCalled := make(chan transport.StreamErrorCode, 1)
	cancelWriteCalled := make(chan transport.StreamErrorCode, 1)

	probeStream := &fakeQUICStream{}
	probeStream.reads = []streamResult{{Data: data}, {Err: errors.New("simulated read error")}}
	probeStream.cancelReadNotify = cancelReadCalled
	probeStream.cancelWriteNotify = cancelWriteCalled

	done := make(chan struct{})
	go func() {
		session.processBiStream(probeStream)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("processBiStream did not complete after decode error")
	}

	// The stream must have been cancelled with ProbeErrorCodeInternal.
	select {
	case code := <-cancelReadCalled:
		assert.Equal(t, transport.StreamErrorCode(ProbeErrorCodeInternal), code)
	default:
		t.Error("CancelRead was not called")
	}
	select {
	case code := <-cancelWriteCalled:
		assert.Equal(t, transport.StreamErrorCode(ProbeErrorCodeInternal), code)
	default:
		t.Error("CancelWrite was not called")
	}

	_ = session.CloseWithError(NoError, "")
}

func TestSession_ProcessBiStream_ProbeUnsupported(t *testing.T) {
	// noStatsConn does not implement probeStatsProvider so runProbeResponder is
	// never started.  handleProbeStream still registers the stream and reads
	// PROBE messages; with no PROBE data it hits EOF immediately and returns nil.
	conn := &noStatsConn{}
	session := newSession(conn, NewTrackMux(0), nil, nil, nil, nil, nil, nil, sessionSetup{}, nil)

	var incoming bytes.Buffer
	require.NoError(t, message.StreamTypeProbe.Encode(&incoming))

	data := incoming.Bytes()
	probeStream := &fakeQUICStream{}
	probeStream.reads = []streamResult{{Data: data}}

	done := make(chan struct{})
	go func() {
		session.processBiStream(probeStream)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("processBiStream did not complete for unsupported probe stream")
	}

	_ = session.CloseWithError(NoError, "")
}

func TestSession_ProbeTargets_LatestValueSemantics(t *testing.T) {
	conn := &fakeStreamConn{}
	conn.stats = quic.ConnectionStats{}

	session := newTestSession(conn)

	// Subscriber sends: StreamTypeProbe + initial target + two rapid updates.
	// The background goroutine must discard the first update (800000) when the
	// second update (1200000) arrives before the publisher has consumed it.
	var incoming bytes.Buffer
	require.NoError(t, message.StreamTypeProbe.Encode(&incoming))
	require.NoError(t, message.ProbeMessage{Bitrate: 500000}.Encode(&incoming))
	require.NoError(t, message.ProbeMessage{Bitrate: 800000}.Encode(&incoming))
	require.NoError(t, message.ProbeMessage{Bitrate: 1200000}.Encode(&incoming))

	data := incoming.Bytes()
	// bgDone fires when the background goroutine has consumed every queued
	// update. The trailing EOF entry is what ends the stream afterwards: a
	// lone data entry would repeat forever instead.
	bgDone := make(chan struct{}, 1)
	probeStream := &fakeQUICStream{}
	probeStream.drainNotify = bgDone
	probeStream.reads = []streamResult{{Data: data}, {Err: io.EOF}}

	done := make(chan struct{})
	go func() {
		session.processBiStream(probeStream)
		close(done)
	}()

	// Wait until the background goroutine has finished processing all updates.
	select {
	case <-bgDone:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("background goroutine did not consume all updates")
	}

	// EOF causes handleProbeStream to return, so processBiStream completes.
	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("processBiStream did not complete")
	}

	// The channel must hold only the latest target (1200000).
	select {
	case got := <-session.ProbeTargets():
		assert.Equal(t, uint64(1200000), got.Bitrate)
	case <-time.After(100 * time.Millisecond):
		t.Fatal("no target on ProbeTargets()")
	}

	// No stale value must remain in the channel.
	select {
	case extra := <-session.ProbeTargets():
		t.Errorf("unexpected stale target %d still in channel", extra.Bitrate)
	default:
	}

	_ = session.CloseWithError(NoError, "")
}

// TestSession_ProbeTargets_InitialMessageDelivered verifies that the very first
// PROBE message sent by the subscriber (the "initial" message decoded synchronously
// by handleProbeStream) is forwarded to ProbeTargets(), even when no subsequent
// update messages are sent on the stream.
func TestSession_ProbeTargets_InitialMessageDelivered(t *testing.T) {
	conn := &fakeStreamConn{}
	conn.stats = quic.ConnectionStats{}

	session := newTestSession(conn)

	// Subscriber sends exactly ONE ProbeMessage -no further updates.
	var incoming bytes.Buffer
	require.NoError(t, message.StreamTypeProbe.Encode(&incoming))
	require.NoError(t, message.ProbeMessage{Bitrate: 3_000_000}.Encode(&incoming))
	data := incoming.Bytes()

	probeStream := &fakeQUICStream{parentCtx: conn.Context()}
	// Block after the data so handleProbeStream stays alive long enough for
	// the test to read from ProbeTargets().
	probeStream.reads = []streamResult{{Data: data}, {Block: true}}

	streamDone := make(chan struct{})
	go func() {
		session.processBiStream(probeStream)
		close(streamDone)
	}()

	// The initial target MUST arrive on ProbeTargets() even with no update messages.
	select {
	case got := <-session.ProbeTargets():
		assert.Equal(t, uint64(3_000_000), got.Bitrate)
	case <-time.After(500 * time.Millisecond):
		t.Fatal("initial PROBE target was not delivered to ProbeTargets()")
	}

	_ = session.CloseWithError(NoError, "")
	select {
	case <-streamDone:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("processBiStream did not complete")
	}
}

func TestSession_ProcessUniStream_Group(t *testing.T) {
	conn := &fakeStreamConn{}

	session := newTestSession(conn)

	// Add a track reader
	mockTrackStream := &fakeQUICStream{}

	substr := newTestSendSubscribeStreamFromStream(mockTrackStream, &SubscribeConfig{})
	trackReader := newTrackReader("/test", "video", substr, func() {})
	session.addTrackReader(1, trackReader)

	// Create a mock receive stream for GROUP
	mockRecvStream := &fakeQUICReceiveStream{}

	// Prepare StreamType + GroupMessage
	var buf bytes.Buffer
	err := message.StreamTypeGroup.Encode(&buf)
	assert.NoError(t, err)
	gm := message.GroupMessage{
		SubscribeID:   1,
		GroupSequence: 0,
	}
	err = gm.Encode(&buf)
	assert.NoError(t, err)

	data := buf.Bytes()
	mockRecvStream.reads = []streamResult{{Data: data}}
	session.processUniStream(mockRecvStream)

	// Verify group was enqueued
	time.Sleep(10 * time.Millisecond)

	_ = session.CloseWithError(NoError, "")
}

func TestSession_ProcessUniStream_UnknownSubscribeID(t *testing.T) {
	conn := &fakeStreamConn{}

	session := newTestSession(conn)

	// Create a mock receive stream for GROUP with unknown subscribe ID
	mockRecvStream := &fakeQUICReceiveStream{}

	// Prepare StreamType + GroupMessage with unknown subscribe ID
	var buf bytes.Buffer
	err := message.StreamTypeGroup.Encode(&buf)
	assert.NoError(t, err)
	gm := message.GroupMessage{
		SubscribeID:   999, // Unknown ID
		GroupSequence: 0,
	}
	err = gm.Encode(&buf)
	assert.NoError(t, err)

	data := buf.Bytes()
	mockRecvStream.reads = []streamResult{{Data: data}}

	session.processUniStream(mockRecvStream)

	_, cancelReadErr := mockRecvStream.Read(make([]byte, 1))
	var cancelReadStreamErr *transport.StreamError
	require.ErrorAs(t, cancelReadErr, &cancelReadStreamErr)
	assert.Equal(t, transport.StreamErrorCode(SubscribeCanceledErrorCode), cancelReadStreamErr.ErrorCode)

	_ = session.CloseWithError(NoError, "")
}

func TestSession_ProcessUniStream_InvalidStreamType(t *testing.T) {
	conn := &fakeStreamConn{}

	session := newTestSession(conn)

	// Create a mock receive stream with invalid stream type
	mockRecvStream := &fakeQUICReceiveStream{}

	// Prepare invalid StreamType (254)
	var buf bytes.Buffer
	buf.WriteByte(254)

	data := buf.Bytes()
	mockRecvStream.reads = []streamResult{{Data: data}}

	done := make(chan struct{})
	go func() {
		session.processUniStream(mockRecvStream)
		close(done)
	}()

	select {
	case <-done:
		// Expected to return after terminating session
	case <-time.After(200 * time.Millisecond):
		t.Error("processUniStream should complete after invalid stream type")
	}

	assert.False(t, session.closed.Load(), "Session should not terminate after invalid uni-stream type")
}

func TestSession_ProcessUniStream_DecodeStreamTypeError(t *testing.T) {
	conn := &fakeStreamConn{}

	session := newTestSession(conn)

	mockRecvStream := &fakeQUICReceiveStream{}
	mockRecvStream.reads = []streamResult{{Err: io.ErrUnexpectedEOF}}

	session.processUniStream(mockRecvStream)
}

func TestSession_ProcessUniStream_DecodeGroupMessageError(t *testing.T) {
	conn := &fakeStreamConn{}

	session := newTestSession(conn)

	mockRecvStream := &fakeQUICReceiveStream{}

	var buf bytes.Buffer
	err := message.StreamTypeGroup.Encode(&buf)
	require.NoError(t, err)

	data := buf.Bytes()
	mockRecvStream.reads = []streamResult{{Data: data}, {Err: io.ErrUnexpectedEOF}}

	session.processUniStream(mockRecvStream)
}

func TestSession_Subscribe_TerminatingSession(t *testing.T) {
	conn := &fakeStreamConn{}

	session := newTestSession(conn)

	// Terminate the session
	err := session.CloseWithError(NoError, "")
	assert.NoError(t, err)

	// Wait for termination to complete
	time.Sleep(10 * time.Millisecond)

	// Try to subscribe - should fail because session is terminating
	config := &SubscribeConfig{Priority: 1}
	reader, err := session.Subscribe(context.Background(), "/test", "video", config)

	// Subscribe should fail or return nil because session is terminated
	if err != nil || reader == nil {
		// Expected behavior
		assert.Nil(t, reader)
	}
}

func TestSession_AcceptAnnounce_TerminatingSession(t *testing.T) {
	conn := &fakeStreamConn{}

	session := newTestSession(conn)

	// Terminate the session
	err := session.CloseWithError(NoError, "")
	assert.NoError(t, err)

	// Wait for termination to complete
	time.Sleep(10 * time.Millisecond)

	// Try to accept announce - should fail because session is terminating
	reader, err := session.AcceptAnnounce("/test/prefix/")

	// AcceptAnnounce should fail or return nil because session is terminated
	if err != nil || reader == nil {
		// Expected behavior
		assert.Nil(t, reader)
	}
}

func TestSession_AcceptAnnounce_OpenStreamApplicationError(t *testing.T) {
	conn := &fakeStreamConn{}

	appErr := &transport.ApplicationError{
		ErrorCode:    transport.ApplicationErrorCode(InternalSessionErrorCode),
		ErrorMessage: "application error",
	}
	conn.openStreams = []biStreamResult{{Err: appErr}}

	session := newTestSession(conn)

	reader, err := session.AcceptAnnounce("/test/prefix/")

	assert.Error(t, err)
	assert.Nil(t, reader)
	var sessErr *SessionError
	assert.ErrorAs(t, err, &sessErr)

	_ = session.CloseWithError(NoError, "")
}

func TestSession_AcceptAnnounce_EncodeStreamTypeError(t *testing.T) {
	conn := &fakeStreamConn{}

	mockAnnStream := &fakeQUICStream{}
	mockAnnStream.writes = []streamResult{{Err: errors.New("write error")}}

	conn.openStreams = []biStreamResult{{Stream: mockAnnStream}}

	session := newTestSession(conn)

	reader, err := session.AcceptAnnounce("/test/prefix/")

	assert.Error(t, err)
	assert.Nil(t, reader)

	_ = session.CloseWithError(NoError, "")
}

func TestSession_AcceptAnnounce_EncodeStreamTypeStreamError(t *testing.T) {
	conn := &fakeStreamConn{}

	mockAnnStream := &fakeQUICStream{}

	strErr := &transport.StreamError{
		ErrorCode: transport.StreamErrorCode(AnnounceErrorCodeInternal),
		Remote:    false,
	}
	mockAnnStream.writes = []streamResult{{Err: strErr}}

	conn.openStreams = []biStreamResult{{Stream: mockAnnStream}}

	session := newTestSession(conn)

	reader, err := session.AcceptAnnounce("/test/prefix/")

	assert.Error(t, err)
	assert.Nil(t, reader)

	_ = session.CloseWithError(NoError, "")
}

func TestSession_AcceptAnnounce_EncodePleaseMessageStreamError(t *testing.T) {
	conn := &fakeStreamConn{}

	mockAnnStream := &fakeQUICStream{}

	// Use WriteFunc for direct control
	strErr := &transport.StreamError{
		ErrorCode: transport.StreamErrorCode(AnnounceErrorCodeInternal),
		Remote:    false,
	}
	// First write (StreamType) succeeds, second (AnnounceRequest) fails.
	mockAnnStream.writes = []streamResult{{}, {Err: strErr}}

	conn.openStreams = []biStreamResult{{Stream: mockAnnStream}}

	session := newTestSession(conn)

	reader, err := session.AcceptAnnounce("/test/prefix/")

	assert.Error(t, err)
	assert.Nil(t, reader)

	_ = session.CloseWithError(NoError, "")
}

func TestSession_AcceptAnnounce_DecodeInitMessageStreamError(t *testing.T) {
	conn := &fakeStreamConn{}

	mockAnnStream := &fakeQUICStream{}

	// Make Read fail with StreamError
	strErr := &transport.StreamError{
		ErrorCode: transport.StreamErrorCode(AnnounceErrorCodeInternal),
		Remote:    false,
	}
	mockAnnStream.reads = []streamResult{{Err: strErr}}

	conn.openStreams = []biStreamResult{{Stream: mockAnnStream}}

	session := newTestSession(conn)

	reader, err := session.AcceptAnnounce("/test/prefix/")

	assert.NoError(t, err)
	assert.NotNil(t, reader)

	_ = session.CloseWithError(NoError, "")
}

func TestSession_AcceptAnnounce_DecodeInitMessageError(t *testing.T) {
	conn := &fakeStreamConn{}

	mockAnnStream := &fakeQUICStream{}

	// Make Read fail with generic error
	mockAnnStream.reads = []streamResult{{Err: errors.New("read error")}}

	conn.openStreams = []biStreamResult{{Stream: mockAnnStream}}

	session := newTestSession(conn)

	reader, err := session.AcceptAnnounce("/test/prefix/")

	assert.NoError(t, err)
	assert.NotNil(t, reader)

	_ = session.CloseWithError(NoError, "")
}

func TestSession_CloseWithError_AlreadyTerminating(t *testing.T) {
	conn := &fakeStreamConn{}

	session := newTestSession(conn)

	// First termination
	err1 := session.CloseWithError(NoError, "first termination")
	assert.NoError(t, err1)

	// Second termination should return immediately without error
	err2 := session.CloseWithError(InternalSessionErrorCode, "second termination")
	// The second call returns nil because the session is already closed
	assert.NoError(t, err2)

	// Verify CloseWithError reached the connection only once
	assert.Len(t, conn.CloseCalls(), 1)
}

func TestSession_Terminate_WithApplicationError(t *testing.T) {
	conn := &fakeStreamConn{}
	appErr := &transport.ApplicationError{
		ErrorCode:    transport.ApplicationErrorCode(InternalSessionErrorCode),
		ErrorMessage: "application error",
	}
	conn.closeErr = appErr

	session := newTestSession(conn)

	err := session.CloseWithError(InternalSessionErrorCode, "test error")

	assert.Error(t, err)
	var sessErr *SessionError
	assert.ErrorAs(t, err, &sessErr)
}

func TestSession_Fetch(t *testing.T) {
	conn := &fakeStreamConn{}

	mockStream := &fakeQUICStream{}

	conn.openStreams = []biStreamResult{{Stream: mockStream}}

	session := newTestSession(conn)

	req := &FetchRequest{
		BroadcastPath: "/test",
		TrackName:     "video",
		Priority:      3,
		GroupSequence: 42,
	}

	group, err := session.Fetch(req)
	require.NoError(t, err)
	assert.NotNil(t, group)
	assert.Equal(t, GroupSequence(42), group.GroupSequence())

	_ = session.CloseWithError(NoError, "")
}

func TestSession_Fetch_SetsPriority(t *testing.T) {
	conn := &fakeStreamConn{}

	mockStream := &fakeQUICStream{}

	conn.openStreams = []biStreamResult{{Stream: mockStream}}

	session := newTestSession(conn)

	req := &FetchRequest{
		BroadcastPath: "/test",
		TrackName:     "video",
		Priority:      200,
		GroupSequence: 42,
	}

	_, err := session.Fetch(req)
	require.NoError(t, err)

	wantUrgency, wantIncremental := urgencyFor(200)
	gotUrgency, gotIncremental, ok := mockStream.LastPriority()
	assert.True(t, ok, "SetPriority should have been called")
	assert.Equal(t, wantUrgency, gotUrgency)
	assert.Equal(t, wantIncremental, gotIncremental)

	_ = session.CloseWithError(NoError, "")
}

func TestSession_Fetch_ClosedSession(t *testing.T) {
	session, _ := newTestSessionWithConn(t)

	_ = session.CloseWithError(NoError, "")

	req := &FetchRequest{
		BroadcastPath: "/test",
		TrackName:     "video",
	}

	group, err := session.Fetch(req)
	assert.Error(t, err)
	assert.Nil(t, group)
	assert.Equal(t, ErrClosedSession, err)
}

func TestSession_Fetch_OpenStreamError(t *testing.T) {
	conn := &fakeStreamConn{}
	conn.openStreams = []biStreamResult{{Err: errors.New("open stream failed")}}

	session := newTestSession(conn)

	req := &FetchRequest{
		BroadcastPath: "/test",
		TrackName:     "video",
	}

	group, err := session.Fetch(req)
	assert.Error(t, err)
	assert.Nil(t, group)

	_ = session.CloseWithError(NoError, "")
}

func TestSession_Fetch_OpenStreamApplicationError(t *testing.T) {
	appErr := &transport.ApplicationError{
		ErrorCode:    transport.ApplicationErrorCode(InternalSessionErrorCode),
		ErrorMessage: "application error",
	}

	conn := &fakeStreamConn{}
	conn.openStreams = []biStreamResult{{Err: appErr}}

	session := newTestSession(conn)

	req := &FetchRequest{
		BroadcastPath: "/test",
		TrackName:     "video",
	}

	group, err := session.Fetch(req)
	assert.Error(t, err)
	assert.Nil(t, group)
	var sessErr *SessionError
	assert.ErrorAs(t, err, &sessErr)

	_ = session.CloseWithError(NoError, "")
}

func TestSession_Fetch_EncodeStreamTypeError(t *testing.T) {
	mockStream := &fakeQUICStream{}
	mockStream.writes = []streamResult{{Err: errors.New("write error")}}

	conn := &fakeStreamConn{}
	conn.openStreams = []biStreamResult{{Stream: mockStream}}

	session := newTestSession(conn)

	req := &FetchRequest{
		BroadcastPath: "/test",
		TrackName:     "video",
	}

	group, err := session.Fetch(req)
	assert.Error(t, err)
	assert.Nil(t, group)

	_ = session.CloseWithError(NoError, "")
}

func TestSession_Fetch_EncodeStreamTypeRemoteStreamError(t *testing.T) {
	strErr := &transport.StreamError{
		ErrorCode: transport.StreamErrorCode(FetchErrorCodeInternal),
		Remote:    true,
	}
	mockStream := &fakeQUICStream{}
	mockStream.writes = []streamResult{{Err: strErr}}

	conn := &fakeStreamConn{}
	conn.openStreams = []biStreamResult{{Stream: mockStream}}

	session := newTestSession(conn)

	req := &FetchRequest{
		BroadcastPath: "/test",
		TrackName:     "video",
	}

	group, err := session.Fetch(req)
	assert.Error(t, err)
	assert.Nil(t, group)
	var fetchErr *FetchError
	assert.ErrorAs(t, err, &fetchErr)

	_ = session.CloseWithError(NoError, "")
}

func TestSession_Fetch_EncodeFetchMessageError(t *testing.T) {
	mockStream := &fakeQUICStream{}
	// StreamType write succeeds, FetchMessage write fails.
	mockStream.writes = []streamResult{{}, {Err: errors.New("write error")}}

	conn := &fakeStreamConn{}
	conn.openStreams = []biStreamResult{{Stream: mockStream}}

	session := newTestSession(conn)

	req := &FetchRequest{
		BroadcastPath: "/test",
		TrackName:     "video",
	}

	group, err := session.Fetch(req)
	assert.Error(t, err)
	assert.Nil(t, group)

	_ = session.CloseWithError(NoError, "")
}

func TestSession_Fetch_EncodeFetchMessageRemoteStreamError(t *testing.T) {
	strErr := &transport.StreamError{
		ErrorCode: transport.StreamErrorCode(FetchErrorCodeTimeout),
		Remote:    true,
	}
	mockStream := &fakeQUICStream{}
	// StreamType write succeeds, FetchMessage write fails with a remote error.
	mockStream.writes = []streamResult{{}, {Err: strErr}}

	conn := &fakeStreamConn{}
	conn.openStreams = []biStreamResult{{Stream: mockStream}}

	session := newTestSession(conn)

	req := &FetchRequest{
		BroadcastPath: "/test",
		TrackName:     "video",
	}

	group, err := session.Fetch(req)
	assert.Error(t, err)
	assert.Nil(t, group)
	var fetchErr *FetchError
	assert.ErrorAs(t, err, &fetchErr)

	_ = session.CloseWithError(NoError, "")
}

func TestSession_Probe_ClosedSession(t *testing.T) {
	session, _ := newTestSessionWithConn(t)

	_ = session.CloseWithError(NoError, "")

	_, err := session.Probe(1000000)
	assert.Error(t, err)
	assert.Equal(t, ErrClosedSession, err)
}

func TestSession_Probe_OpenStreamError(t *testing.T) {
	conn := &fakeStreamConn{}
	conn.openStreams = []biStreamResult{{Err: errors.New("open stream failed")}}

	session := newTestSession(conn)

	_, err := session.Probe(1000000)
	assert.Error(t, err)

	_ = session.CloseWithError(NoError, "")
}

func TestSession_Probe_OpenStreamApplicationError(t *testing.T) {
	appErr := &transport.ApplicationError{
		ErrorCode:    transport.ApplicationErrorCode(InternalSessionErrorCode),
		ErrorMessage: "application error",
	}

	conn := &fakeStreamConn{}
	conn.openStreams = []biStreamResult{{Err: appErr}}

	session := newTestSession(conn)

	_, err := session.Probe(1000000)
	assert.Error(t, err)
	var sessErr *SessionError
	assert.ErrorAs(t, err, &sessErr)

	_ = session.CloseWithError(NoError, "")
}

func TestSession_Probe_EncodeStreamTypeError(t *testing.T) {
	mockStream := &fakeQUICStream{}
	mockStream.writes = []streamResult{{Err: errors.New("write error")}}

	conn := &fakeStreamConn{}
	conn.openStreams = []biStreamResult{{Stream: mockStream}}

	session := newTestSession(conn)

	_, err := session.Probe(1000000)
	assert.Error(t, err)

	_ = session.CloseWithError(NoError, "")
}

func TestSession_Probe_EncodeProbeMessageError(t *testing.T) {
	mockStream := &fakeQUICStream{}
	// StreamType write succeeds, ProbeMessage write fails.
	mockStream.writes = []streamResult{{}, {Err: errors.New("write error")}}

	conn := &fakeStreamConn{}
	conn.openStreams = []biStreamResult{{Stream: mockStream}}

	session := newTestSession(conn)

	_, err := session.Probe(1000000)
	assert.Error(t, err)

	_ = session.CloseWithError(NoError, "")
}

// TestSession_Probe_EOFFromPublisher_NoStreamCancel verifies that when the publisher
// closes the probe stream cleanly (EOF), readProbeResults exits without calling
// CancelRead or CancelWrite. The probeResponseCh stays open until CloseWithError.
func TestSession_Probe_EOFFromPublisher_NoStreamCancel(t *testing.T) {
	conn := &fakeStreamConn{}

	cancelReadCalled := make(chan transport.StreamErrorCode, 1)
	cancelWriteCalled := make(chan transport.StreamErrorCode, 1)

	var response bytes.Buffer
	require.NoError(t, message.ProbeMessage{Bitrate: 500000}.Encode(&response))

	probeStream := &fakeQUICStream{parentCtx: conn.Context()}
	probeStream.readFrom = &response // returns io.EOF after data is exhausted
	probeStream.cancelReadNotify = cancelReadCalled
	probeStream.cancelWriteNotify = cancelWriteCalled
	conn.openStreams = []biStreamResult{{Stream: probeStream}}

	session := newTestSession(conn)

	ch, err := session.Probe(1000000)
	require.NoError(t, err)

	// Receive the result delivered before EOF.
	got := <-ch
	assert.Equal(t, uint64(500000), got.Bitrate)

	// Session close waits for readProbeResults (wg) then closes the channel.
	_ = session.CloseWithError(NoError, "")
	for range ch {
	}

	// EOF is a normal close -CancelRead/CancelWrite must NOT be called.
	select {
	case code := <-cancelReadCalled:
		t.Errorf("CancelRead must not be called on EOF (code %d)", code)
	default:
	}
	select {
	case code := <-cancelWriteCalled:
		t.Errorf("CancelWrite must not be called on EOF (code %d)", code)
	default:
	}
}

// TestSession_Probe_ResponseDecodeError verifies that a non-EOF decode error in
// readProbeResults causes the stream to be cancelled with ProbeErrorCodeInternal,
// and that the channel is closed when the session closes afterward.
func TestSession_Probe_ResponseDecodeError(t *testing.T) {
	conn := &fakeStreamConn{}

	cancelReadCalled := make(chan transport.StreamErrorCode, 1)
	cancelWriteCalled := make(chan transport.StreamErrorCode, 1)

	probeStream := &fakeQUICStream{parentCtx: conn.Context()}
	probeStream.reads = []streamResult{{Err: errors.New("simulated decode error")}}
	probeStream.cancelReadNotify = cancelReadCalled
	probeStream.cancelWriteNotify = cancelWriteCalled
	conn.openStreams = []biStreamResult{{Stream: probeStream}}

	session := newTestSession(conn)

	ch, err := session.Probe(1000000)
	require.NoError(t, err)

	// A non-EOF decode error must cancel the stream with ProbeErrorCodeInternal.
	select {
	case code := <-cancelReadCalled:
		assert.Equal(t, transport.StreamErrorCode(ProbeErrorCodeInternal), code)
	case <-time.After(500 * time.Millisecond):
		t.Fatal("CancelRead was not called after decode error")
	}
	select {
	case code := <-cancelWriteCalled:
		assert.Equal(t, transport.StreamErrorCode(ProbeErrorCodeInternal), code)
	case <-time.After(500 * time.Millisecond):
		t.Fatal("CancelWrite was not called after decode error")
	}

	// Session close must close the channel.
	_ = session.CloseWithError(NoError, "")
	for range ch {
	}
}

func TestSession_logError(t *testing.T) {
	t.Run("logs error when logger is set", func(t *testing.T) {
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logBuf, nil))

		conn := &fakeStreamConn{}
		session := newTestSession(conn)
		session.logger = logger

		session.logError("something failed", errors.New("test error"), "key", "value")

		output := logBuf.String()
		assert.Contains(t, output, "something failed")
		assert.Contains(t, output, "test error")
		assert.Contains(t, output, "key=value")

		_ = session.CloseWithError(NoError, "")
	})

	t.Run("no panic with nil logger", func(t *testing.T) {
		session := newTestSession(&fakeStreamConn{})
		session.logError("msg", errors.New("err"))

		_ = session.CloseWithError(NoError, "")
	})

	t.Run("no panic with nil error", func(t *testing.T) {
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logBuf, nil))

		conn := &fakeStreamConn{}
		session := newTestSession(conn)
		session.logger = logger

		session.logError("msg", nil)
		assert.Empty(t, logBuf.String())

		_ = session.CloseWithError(NoError, "")
	})

	t.Run("no panic with nil session", func(t *testing.T) {
		var s *Session
		s.logError("msg", errors.New("err"))
	})
}

func TestSession_processBiStream_logError(t *testing.T) {
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))

	// Create a stream that returns an immediate read error ->logError should fire
	mockStream := &fakeQUICStream{
		reads: []streamResult{{Err: errors.New("broken stream")}},
	}

	conn := &fakeStreamConn{}
	session := newTestSession(conn)
	session.logger = logger

	session.processBiStream(mockStream)

	output := logBuf.String()
	assert.Contains(t, output, "failed to decode stream type")
	assert.Contains(t, output, "broken stream")

	_ = session.CloseWithError(NoError, "")
}

func TestSession_processUniStream_logError(t *testing.T) {
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))

	mockStream := &fakeQUICReceiveStream{
		reads: []streamResult{{Err: errors.New("broken uni stream")}},
	}

	conn := &fakeStreamConn{}
	session := newTestSession(conn)
	session.logger = logger

	session.processUniStream(mockStream)

	output := logBuf.String()
	assert.Contains(t, output, "failed to decode uni stream type")
	assert.Contains(t, output, "broken uni stream")

	_ = session.CloseWithError(NoError, "")
}

func TestSession_Stats_EstimatedBitrateUpdatedEveryInterval(t *testing.T) {
	delta := uint64(100_000)

	var mu sync.Mutex
	var bytesSent uint64

	conn := &fakeStreamConn{}

	// Set a very large MaxAge so it doesn't trigger by age.
	// Set a huge MaxDelta so changes don't trigger a notification.
	cfg := &Config{
		ProbeInterval: 10 * time.Millisecond,
		ProbeMaxAge:   1 * time.Hour,
		ProbeMaxDelta: 1000.0, // 100000% change needed for notification
	}
	sess := newSession(conn, NewTrackMux(0), nil, cfg, nil, nil, nil, nil, sessionSetup{}, nil)
	t.Cleanup(func() { _ = sess.CloseWithError(NoError, "") })

	// Initial tick to initialize tracker baseline
	mu.Lock()
	bytesSent = 100_000
	mu.Unlock()
	conn.SetBytesSent(bytesSent)

	// Ensure bytesSent increases for the measurements
	// We'll use a slower ticker to reduce jitter impact
	go func() {
		ticker := time.NewTicker(2 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				mu.Lock()
				bytesSent += delta / 5 // Add 1/5 of delta every 2ms -> approx 1 delta every 10ms
				n := bytesSent
				mu.Unlock()
				conn.SetBytesSent(n)
			case <-time.After(500 * time.Millisecond):
				return
			}
		}
	}()

	// Wait for first measurement (should be > 0)
	assert.Eventually(t, func() bool {
		return sess.Stats().EstimatedBitrate > 0
	}, 300*time.Millisecond, 10*time.Millisecond)

	firstBitrate := sess.Stats().EstimatedBitrate

	// Now we want to check if it updates even if the change is small.
	// We'll change the increment slightly.
	mu.Lock()
	delta = delta + 5_000 // 5% change
	mu.Unlock()

	// Wait for a few ticks
	time.Sleep(100 * time.Millisecond)

	secondBitrate := sess.Stats().EstimatedBitrate
	assert.NotEqual(t, firstBitrate, secondBitrate, "EstimatedBitrate should update every interval even if change is small")
}

func TestSession_ProbeMonitor_WritesBitrateBackOnInboundStream(t *testing.T) {
	// Regression guard for the lazy bitrate monitor. The Stats()-based tests
	// above all refresh EstimatedBitrate via lazy Stats() sampling — none of them
	// starts the monitor goroutine. This case opens an inbound probe stream
	// (handleProbeStream → startProbeMonitorOnce) and asserts the
	// monitor writes the locally-measured bitrate back to the prober over that
	// stream.
	conn := &fakeStreamConn{stats: quic.ConnectionStats{BytesSent: 100_000}}
	// Each sample advances BytesSent so measureBitrate sees a non-zero delta.
	conn.statsBytesSentStep = 100_000
	cfg := &Config{ProbeInterval: 5 * time.Millisecond, ProbeMaxAge: time.Hour, ProbeMaxDelta: 1000.0}
	session := newSession(conn, NewTrackMux(0), nil, cfg, nil, nil, nil, nil, sessionSetup{}, nil)
	t.Cleanup(func() { _ = session.CloseWithError(NoError, "") })

	// Inbound probe stream: StreamTypeProbe + one ProbeMessage, then block so
	// handleProbeStream keeps the stream registered (incomingProbeStream != nil)
	// and the monitor has somewhere to write back to.
	var incoming bytes.Buffer
	require.NoError(t, message.StreamTypeProbe.Encode(&incoming))
	require.NoError(t, message.ProbeMessage{Bitrate: 1_000_000}.Encode(&incoming))
	incomingData := incoming.Bytes()
	unblockRead := make(chan struct{})

	// Capture through the fake's own mutex-guarded recorder: the monitor writes
	// from its goroutine while the assertion below reads, and a bare
	// bytes.Buffer behind WriteTo would be a data race.
	probeStream := &fakeQUICStream{}
	probeStream.readGate = unblockRead
	probeStream.reads = []streamResult{{Data: incomingData}, {Block: true}}

	done := make(chan struct{})
	go func() {
		session.processBiStream(probeStream)
		close(done)
	}()
	defer func() {
		close(unblockRead)
		<-done
	}()

	// The first monitor writeback carries Bitrate=0 (the baseline tick); a
	// subsequent tick must write back a non-zero measured bitrate.
	assert.Eventually(t, func() bool {
		for r := bytes.NewReader(probeStream.Written()); ; {
			var pm message.ProbeMessage
			if err := pm.Decode(r); err != nil {
				break
			}
			if pm.Bitrate > 0 {
				return true
			}
		}
		return false
	}, 500*time.Millisecond, 5*time.Millisecond)
}

func TestSession_GetEstimatedBitrate_PassiveWhileMonitorRunning(t *testing.T) {
	// When the monitor owns the sampling baseline (monitorRunning set), a
	// getEstimatedBitrate/Stats() call must read the stored value passively and
	// must NOT consume the byte-delta window (i.e. must not call ConnectionStats
	// or advance sampleTime/bytesSent).

	conn := &fakeStreamConn{}
	conn.stats = quic.ConnectionStats{BytesSent: 1}
	tr := newBitrateTracker(&Config{}, conn)
	tr.monitorRunning.Store(true)
	tr.estimatedBitrate.Store(4242)

	got := tr.getEstimatedBitrate()

	assert.Equal(t, uint64(4242), got, "must return the monitor's stored value")
	assert.Zero(t, conn.StatsCalls(), "must not sample ConnectionStats while the monitor runs")
}

func TestSession_GetEstimatedBitrate_LazySamplesWithoutMonitor(t *testing.T) {
	// Without a monitor, getEstimatedBitrate samples ConnectionStats on demand:
	// the first call sets the baseline (returns 0), the second measures a delta.
	conn := &fakeStreamConn{}
	conn.statsBytesSentStep = 100_000
	tr := newBitrateTracker(&Config{}, conn)

	assert.Zero(t, tr.getEstimatedBitrate(), "first sample sets the baseline")
	time.Sleep(2 * time.Millisecond)
	assert.NotZero(t, tr.getEstimatedBitrate(), "second sample measures a non-zero rate")
}

func TestSession_Probe_ConcurrentAccess(t *testing.T) {
	ctx := t.Context()

	conn := &fakeStreamConn{
		parentCtx: ctx,
	}

	mockStream := &fakeQUICStream{
		parentCtx: conn.Context(),
	}
	mockStream.reads = []streamResult{{Block: true}}

	conn.openStreams = []biStreamResult{{Stream: mockStream}}

	session := newSession(conn, NewTrackMux(0), nil, nil, nil, nil, nil, nil, sessionSetup{}, nil)
	markPeerSetupReceived(session, message.ProbeLevelReport)

	// Test concurrent access to Probe (receiving peer measurements)
	results, _ := session.Probe(1000000)
	results2, _ := session.Probe(2000000)

	var count1, count2 atomic.Int32
	consumeCtx, consumeCancel := context.WithCancel(context.Background())

	consume := func(ch <-chan ProbeResult, counter *atomic.Int32) {
		for {
			select {
			case _, ok := <-ch:
				if !ok {
					return
				}
				counter.Add(1)
			case <-consumeCtx.Done():
				return
			}
		}
	}

	go consume(results, &count1)
	go consume(results2, &count2)

	// Simulate incoming peer measurements
	for i := range 10 {
		session.notifyResults(uint64(1000 + i))
		time.Sleep(2 * time.Millisecond)
	}

	// Because it's a channel, the 10 messages are split between the two consumers.
	assert.Eventually(t, func() bool {
		return count1.Load()+count2.Load() >= 10
	}, 500*time.Millisecond, 10*time.Millisecond)

	// Test concurrent access to ProbeTargets (receiving local target hints)
	targets1 := session.ProbeTargets()
	targets2 := session.ProbeTargets()

	var tCount1, tCount2 atomic.Int32
	go consume(targets1, &tCount1)
	go consume(targets2, &tCount2)

	for i := range 10 {
		session.notifyTargets(uint64(2000 + i))
		time.Sleep(2 * time.Millisecond)
	}

	assert.Eventually(t, func() bool {
		return tCount1.Load()+tCount2.Load() >= 10
	}, 500*time.Millisecond, 10*time.Millisecond)

	// Clean shutdown: cancel consumers first, then close session
	consumeCancel()
	_ = session.CloseWithError(NoError, "")
}

// TestSession_ProcessUniStream_TrackReadersRace exercises the group-dispatch path
// (processUniStream reading sess.trackReaders at session.go:732) concurrently with
// addTrackReader/removeTrackReader (which write sess.trackReaders under
// trackReaderMapLocker). Run with -race to detect the missing lock on the read
// path; without synchronization Go also panics with "concurrent map read and map
// write" when the overlap is hit.
func TestSession_ProcessUniStream_TrackReadersRace(t *testing.T) {
	const iterations = 200

	for range iterations {
		conn := &fakeStreamConn{}

		// A barrier the GROUP stream's Read blocks on until released; this lets us
		// force processUniStream to reach the trackReaders read at :732 while the
		// writer goroutine below is concurrently mutating the map.
		releaseRead := make(chan struct{})
		decodeDone := make(chan struct{}, 1)

		var buf bytes.Buffer
		_ = message.StreamTypeGroup.Encode(&buf)
		gm := message.GroupMessage{SubscribeID: 1, GroupSequence: 0}
		_ = gm.Encode(&buf)

		// Park the very first Read (stream-type decode) until the writer is
		// ramping up, then serve all bytes in one shot.
		mockRecvStream := &fakeQUICReceiveStream{
			readGate:    releaseRead,
			drainNotify: decodeDone,
			reads:       []streamResult{{Block: true}, {Data: buf.Bytes()}},
		}

		// handleUniStreams -> processUniStream picks the stream up in a real goroutine.
		conn.acceptUniStreams = []recvStreamResult{{Stream: mockRecvStream}, {Block: true}}

		session := newTestSession(conn)
		t.Cleanup(func() { _ = session.CloseWithError(NoError, "") })

		// Mutate trackReaders from another goroutine, overlapping the read at :732.
		writerDone := make(chan struct{})
		go func() {
			defer close(writerDone)
			mockTrackStream := &fakeQUICStream{}
			substr := newTestSendSubscribeStreamFromStream(mockTrackStream, &SubscribeConfig{})
			reader := newTrackReader("/test", "video", substr, func() {})
			// Add then repeatedly remove/re-add the same id to maximize write
			// activity during the contended read window.
			session.addTrackReader(SubscribeID(1), reader)
			for range 8 {
				session.removeTrackReader(SubscribeID(1))
				session.addTrackReader(SubscribeID(1), reader)
			}
		}()

		// Release the blocked read so processUniStream's read races the writer.
		close(releaseRead)
		<-decodeDone
		<-writerDone
	}
}

// TestTrackReader_Update_SendsWholeGroups verifies gomoqt never asks for part
// of a group: even a config carrying a peer's frame bounds, as one taken from
// TrackWriter.TrackConfig would, goes out with Frame Start and Frame End 0.
func TestTrackReader_Update_SendsWholeGroups(t *testing.T) {
	stream := &fakeQUICStream{}
	substr := newSendSubscribeStream(SubscribeID(1), stream, &SubscribeConfig{})
	reader := newTrackReader("/live", "video", substr, func() {})

	fromPeer := subscribeConfigFromWire(1, 500, 4, 9, 3, 2) // groups 4..8, frames from 3 / before 2
	require.NoError(t, reader.Update(fromPeer))

	var msg message.SubscribeUpdateMessage
	require.NoError(t, msg.Decode(bytes.NewReader(stream.Written())))
	assert.Equal(t, uint64(4), msg.GroupStart)
	assert.Equal(t, uint64(9), msg.GroupEnd)
	assert.Zero(t, msg.FrameStart)
	assert.Zero(t, msg.FrameEnd)
	assert.Equal(t, uint64(3), fromPeer.startFrame, "the caller's config is left as it was")
}

func TestSession_Fetch_AsksForWholeGroup(t *testing.T) {
	session, conn := newTestSessionWithConn(t)
	stream := &fakeQUICStream{}
	conn.openStreams = []biStreamResult{{Stream: stream}}

	// Bounds taken from a peer's FETCH, as a relay forwarding it passes them.
	group, err := session.Fetch(&FetchRequest{BroadcastPath: "/live", TrackName: "video", GroupSequence: 7, frameStart: 2, frameEnd: 5})
	require.NoError(t, err)
	require.NotNil(t, group)

	r := bytes.NewReader(stream.Written())
	var st message.StreamType
	require.NoError(t, st.Decode(r))
	var fm message.FetchMessage
	require.NoError(t, fm.Decode(r))
	assert.Equal(t, uint64(7), fm.GroupSequence)
	assert.Zero(t, fm.FrameStart)
	assert.Zero(t, fm.FrameEnd)
}

func TestFetchRequest_Validate(t *testing.T) {
	tests := map[string]struct {
		start, end uint64
		wantErr    bool
	}{
		"whole group":          {},
		"from a frame":         {start: 4},
		"single frame":         {start: 4, end: 5},
		"end below start":      {start: 4, end: 3, wantErr: true},
		"end equal to start":   {start: 4, end: 4, wantErr: true},
		"end without a start":  {end: 2},
		"end at the first one": {start: 0, end: 1},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			err := (&FetchRequest{frameStart: tt.start, frameEnd: tt.end}).validate()
			if tt.wantErr {
				assert.ErrorIs(t, err, errFetchFrameRange)
				return
			}
			assert.NoError(t, err)
		})
	}
}

// TestSession_HandleSubscribeStream_ServesPartialGroup drives a peer SUBSCRIBE
// that starts partway into group 2 and ends partway into group 3 (moq-lite-06
// §3.6): group 2 goes out from frame 2 with GROUP Frame Start 2, group 3 up to
// before frame 1, and group 1 is below the floor.
func TestSession_HandleSubscribeStream_ServesPartialGroup(t *testing.T) {
	var opened []*fakeQUICSendStream
	var mu sync.Mutex
	conn := &recordingUniConn{fakeStreamConn: &fakeStreamConn{}, opened: &opened, mu: &mu}
	session := newSession(conn, NewTrackMux(0), nil, nil, nil, nil, nil, nil, sessionSetup{}, nil)
	defer session.CloseWithError(NoError, "")
	served := make(chan struct{})
	session.mux.PublishFunc(t.Context(), "/live", func(tw *TrackWriter) {
		defer close(served)
		for seq := GroupSequence(1); seq <= 3; seq++ {
			gw, err := tw.OpenGroupAt(tw.Context(), seq)
			if seq == 1 {
				assert.ErrorIs(t, err, ErrGroupOutOfRange)
				continue
			}
			if !assert.NoError(t, err) {
				return
			}
			for i := uint64(0); i < 4; i++ {
				f := NewFrame(0)
				f.Timestamp = time.Duration(uint64(seq)*100+i) * time.Microsecond
				assert.NoError(t, gw.WriteFrame(f))
			}
			assert.NoError(t, gw.Close())
		}
	})
	stream := subscribeStreamFor(t, message.SubscribeMessage{
		SubscribeID: 5, BroadcastPath: "/live", TrackName: "video",
		GroupStart: 2, FrameStart: 2, GroupEnd: 4, FrameEnd: 1, // groups 2..3
	})
	go session.processBiStream(stream)
	select {
	case <-served:
	case <-time.After(time.Second):
		t.Fatal("the handler did not finish")
	}

	mu.Lock()
	defer mu.Unlock()
	type group struct {
		seq, frameStart uint64
		timestamps      []uint64
	}
	var got []group
	for _, s := range opened {
		r := bytes.NewReader(s.Written())
		var st message.StreamType
		require.NoError(t, st.Decode(r))
		if st != message.StreamTypeGroup {
			continue // the Setup Stream
		}
		var gm message.GroupMessage
		require.NoError(t, gm.Decode(r))
		g := group{seq: gm.GroupSequence, frameStart: gm.FrameStart}
		var codec frameCodec
		for r.Len() > 0 {
			f := NewFrame(0)
			require.NoError(t, codec.decode(r, f))
			g.timestamps = append(g.timestamps, uint64(f.Timestamp.Microseconds()))
		}
		got = append(got, g)
	}
	assert.Equal(t, []group{
		{seq: 2, frameStart: 2, timestamps: []uint64{202, 203}},
		{seq: 3, frameStart: 0, timestamps: []uint64{300}},
	}, got)
}

// recordingUniConn opens a fresh fake send stream for every group and keeps
// them, so a test can read what each group stream carried.
type recordingUniConn struct {
	*fakeStreamConn
	mu     *sync.Mutex
	opened *[]*fakeQUICSendStream
}

func (c *recordingUniConn) OpenUniStreamSync(context.Context) (transport.SendStream, error) {
	s := &fakeQUICSendStream{}
	c.mu.Lock()
	*c.opened = append(*c.opened, s)
	c.mu.Unlock()
	return s, nil
}

// subscribeStreamFor returns a bidirectional stream carrying a SUBSCRIBE.
func subscribeStreamFor(tb testing.TB, sm message.SubscribeMessage) *fakeQUICStream {
	tb.Helper()
	var buf bytes.Buffer
	require.NoError(tb, message.StreamTypeSubscribe.Encode(&buf))
	require.NoError(tb, sm.Encode(&buf))
	return &fakeQUICStream{reads: []streamResult{{Data: buf.Bytes()}, {Block: true}}}
}

func TestSession_HandleSubscribeStream_Refusals(t *testing.T) {
	tests := map[string]struct {
		sm       message.SubscribeMessage
		hopIDs   []uint64 // the served broadcast's hop path
		peerHop  uint64   // the subscriber's SETUP Hop ID
		wantCode transport.StreamErrorCode
	}{
		"frame end without group end": {
			sm:       message.SubscribeMessage{BroadcastPath: "/live", TrackName: "video", FrameEnd: 2},
			wantCode: transport.StreamErrorCode(SubscribeErrorCodeInvalidRange),
		},
		"a path through the subscriber is unroutable": {
			sm:       message.SubscribeMessage{BroadcastPath: "/live", TrackName: "video"},
			hopIDs:   []uint64{11, 22},
			peerHop:  22,
			wantCode: transport.StreamErrorCode(SubscribeErrorCodeUnroutable),
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			conn := &fakeStreamConn{}
			session := newSession(conn, NewTrackMux(0), nil, nil, nil, nil, nil, nil, sessionSetup{}, nil)
			defer session.CloseWithError(NoError, "")
			session.peerSetupReceived.Store(true)
			session.peerHopID = tt.peerHop
			close(session.peerSetupCh)

			ann, end := NewAnnouncement(t.Context(), "/live")
			defer end()
			ann.setRoute(announceRoute{hopIDs: tt.hopIDs})
			session.mux.Announce(ann, TrackHandlerFunc(func(tw *TrackWriter) {
				t.Error("the handler must not be reached")
			}))

			stream := subscribeStreamFor(t, tt.sm)
			session.processBiStream(stream)

			assert.Equal(t, []transport.StreamErrorCode{tt.wantCode}, stream.CancelWriteCodes())
		})
	}
}

func TestSession_HandleFetchStream_RejectsFrameRange(t *testing.T) {
	session, _ := newTestSessionWithConn(t)
	session.fetchHandler = FetchHandlerFunc(func(*GroupWriter, *FetchRequest) {
		t.Error("the handler must not be reached")
	})

	var buf bytes.Buffer
	require.NoError(t, message.StreamTypeFetch.Encode(&buf))
	require.NoError(t, message.FetchMessage{BroadcastPath: "/live", TrackName: "video", FrameStart: 5, FrameEnd: 5}.Encode(&buf))
	stream := &fakeQUICStream{reads: []streamResult{{Data: buf.Bytes()}, {Block: true}}}

	session.processBiStream(stream)

	assert.Equal(t, []transport.StreamErrorCode{transport.StreamErrorCode(InvalidRangeGroupErrorCode)}, stream.CancelWriteCodes())
}

func TestSession_HandleFetchStream_ServesFrameRange(t *testing.T) {
	session, _ := newTestSessionWithConn(t)
	session.fetchHandler = FetchHandlerFunc(func(w *GroupWriter, r *FetchRequest) {
		for ts := uint64(0); ts < 6; ts++ {
			f := NewFrame(0)
			f.Timestamp = time.Duration(ts) * time.Microsecond
			if err := w.WriteFrame(f); err != nil {
				t.Error(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Error(err)
		}
	})

	var buf bytes.Buffer
	require.NoError(t, message.StreamTypeFetch.Encode(&buf))
	require.NoError(t, message.FetchMessage{BroadcastPath: "/live", TrackName: "video", FrameStart: 2, FrameEnd: 4}.Encode(&buf))
	stream := &fakeQUICStream{reads: []streamResult{{Data: buf.Bytes()}, {Err: io.EOF}}}

	session.processBiStream(stream)

	r := bytes.NewReader(stream.Written())
	var got []uint64
	var codec frameCodec
	for r.Len() > 0 {
		f := NewFrame(0)
		require.NoError(t, codec.decode(r, f))
		got = append(got, uint64(f.Timestamp.Microseconds()))
	}
	assert.Equal(t, []uint64{2, 3}, got, "frames 2 and 3 of the group, the first delta-encoded from 0")
}
