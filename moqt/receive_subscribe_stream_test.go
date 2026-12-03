package moqt

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/qumo-dev/gomoqt/moqt/internal/message"
	"github.com/qumo-dev/gomoqt/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestReceiveSubscribeStream_ConstructorReadsNothing is the core property behind
// the goroutine reduction: constructing a subscription must not read the stream
// (i.e. must not start a background reader). The stream is touched only when the
// publisher opts into updates by calling readUpdate.
func TestReceiveSubscribeStream_ConstructorReadsNothing(t *testing.T) {
	// Exactly one SUBSCRIBE_UPDATE, then EOF: without the EOF the queue would
	// repeat its last entry, re-serving an update a rogue reader consumed,
	// and the test could never fail.
	synctest.Test(t, func(t *testing.T) {
		buf := &bytes.Buffer{}
		require.NoError(t, message.SubscribeUpdateMessage{SubscriberPriority: 9}.Encode(buf))
		mockStream := &fakeQUICStream{reads: []streamResult{{Data: buf.Bytes()}, {Err: io.EOF}}}

		rss := newReceiveSubscribeStream(SubscribeID(1), mockStream, &SubscribeConfig{})
		synctest.Wait() // a background reader, if one existed, has consumed the update

		got, err := rss.readUpdate()
		require.NoError(t, err, "constructor must not have already consumed the subscribe stream")
		assert.Equal(t, TrackPriority(9), got.Priority)
	})
}

func TestReceiveSubscribeStream_SubscribeID(t *testing.T) {
	rss := newReceiveSubscribeStream(SubscribeID(123), &fakeQUICStream{}, &SubscribeConfig{})

	assert.Equal(t, SubscribeID(123), rss.SubscribeID())
}

func TestReceiveSubscribeStream_TrackConfig(t *testing.T) {
	tests := map[string]struct {
		config *SubscribeConfig
		want   *SubscribeConfig
	}{
		"a config":            {config: &SubscribeConfig{Priority: TrackPriority(10)}, want: &SubscribeConfig{Priority: TrackPriority(10)}},
		"nil is the zero one": {config: nil, want: &SubscribeConfig{}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			rss := newReceiveSubscribeStream(SubscribeID(123), &fakeQUICStream{}, tt.config)

			assert.Equal(t, tt.want, rss.TrackConfig())
		})
	}
}

func TestReceiveSubscribeStream_ReadUpdate(t *testing.T) {
	// One SUBSCRIBE_UPDATE waiting on the stream: readUpdate returns its config
	// and makes it the current TrackConfig.
	buf := &bytes.Buffer{}
	require.NoError(t, message.SubscribeUpdateMessage{SubscriberPriority: 5}.Encode(buf))
	mockStream := &fakeQUICStream{reads: []streamResult{{Data: buf.Bytes()}, {Err: io.EOF}}}

	rss := newReceiveSubscribeStream(SubscribeID(123), mockStream, &SubscribeConfig{Priority: TrackPriority(1)})

	got, err := rss.readUpdate()
	require.NoError(t, err)
	assert.Equal(t, TrackPriority(5), got.Priority, "returned config carries the update")
	assert.Equal(t, TrackPriority(5), rss.TrackConfig().Priority, "TrackConfig reflects the update")
}

func TestReceiveSubscribeStream_ReadUpdate_Sequence(t *testing.T) {
	// Successive calls return successive updates in order.
	buf := &bytes.Buffer{}
	require.NoError(t, message.SubscribeUpdateMessage{SubscriberPriority: 1}.Encode(buf))
	require.NoError(t, message.SubscribeUpdateMessage{SubscriberPriority: 2}.Encode(buf))
	mockStream := &fakeQUICStream{reads: []streamResult{{Data: buf.Bytes()}, {Err: io.EOF}}}

	rss := newReceiveSubscribeStream(SubscribeID(1), mockStream, &SubscribeConfig{})

	first, err := rss.readUpdate()
	require.NoError(t, err)
	assert.Equal(t, TrackPriority(1), first.Priority)

	second, err := rss.readUpdate()
	require.NoError(t, err)
	assert.Equal(t, TrackPriority(2), second.Priority)
}

// The end of the stream is an error, so a caller's read loop terminates.
func TestReceiveSubscribeStream_ReadUpdate_ErrorOnStreamEnd(t *testing.T) {
	rss := newReceiveSubscribeStream(SubscribeID(1), &fakeQUICStream{}, &SubscribeConfig{})

	got, err := rss.readUpdate()
	assert.Error(t, err)
	assert.Nil(t, got)
}

func TestReceiveSubscribeStream_CloseWithError(t *testing.T) {
	mockStream := &fakeQUICStream{}
	rss := newReceiveSubscribeStream(SubscribeID(123), mockStream, &SubscribeConfig{})

	assert.NoError(t, rss.closeWithError(SubscribeErrorCodeNotFound))

	code := []transport.StreamErrorCode{transport.StreamErrorCode(SubscribeErrorCodeNotFound)}
	assert.Equal(t, code, mockStream.CancelReadCodes())
	assert.Equal(t, code, mockStream.CancelWriteCodes())
}

func TestReceiveSubscribeStream_CloseWithError_Idempotent(t *testing.T) {
	// Double close must be safe (no panic, no error) — the caller and the
	// session-teardown path may both close a subscription.
	rss := newReceiveSubscribeStream(SubscribeID(1), &fakeQUICStream{}, &SubscribeConfig{})

	assert.NoError(t, rss.closeWithError(SubscribeErrorCodeInternal))
	assert.NoError(t, rss.closeWithError(SubscribeErrorCodeInternal))
}

func TestReceiveSubscribeStream_ReadUpdate_ConcurrentIsSerialized(t *testing.T) {
	// Two concurrent readUpdate calls must not interleave their Decodes on the
	// stream (readMu serializes them). Two updates are queued; each caller gets
	// exactly one, and both priorities are observed with no torn read.
	buf := &bytes.Buffer{}
	require.NoError(t, message.SubscribeUpdateMessage{SubscriberPriority: 1}.Encode(buf))
	require.NoError(t, message.SubscribeUpdateMessage{SubscriberPriority: 2}.Encode(buf))
	// fakeQUICStream.Read is internally mutex-serialized, so no extra locking
	// is needed here to make concurrent Read calls safe.
	mockStream := &fakeQUICStream{reads: []streamResult{{Data: buf.Bytes()}, {Err: io.EOF}}}

	rss := newReceiveSubscribeStream(SubscribeID(1), mockStream, &SubscribeConfig{})

	var wg sync.WaitGroup
	got := make([]uint8, 2)
	for i := range 2 {
		wg.Go(func() {
			cfg, err := rss.readUpdate()
			if assert.NoError(t, err) {
				got[i] = uint8(cfg.Priority)
			}
		})
	}
	wg.Wait()

	assert.ElementsMatch(t, []uint8{1, 2}, got, "each caller gets a distinct, intact update")
}

func TestReceiveSubscribeStream_Close_DoesNotCancelReadOnGracefulClose(t *testing.T) {
	mockStream := &fakeQUICStream{}

	rss := newReceiveSubscribeStream(SubscribeID(1), mockStream, &SubscribeConfig{})

	// A graceful close must not call CancelRead.
	require.NoError(t, rss.close())

	assert.ErrorIs(t, mockStream.Context().Err(), context.Canceled)
	_, readErr := mockStream.Read(make([]byte, 1))
	var streamErr *transport.StreamError
	assert.False(t, errors.As(readErr, &streamErr))
	assert.ErrorIs(t, readErr, io.EOF)
}
