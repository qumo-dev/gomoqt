package moqt

import (
	"bytes"
	"context"
	"sync"
	"testing"
	"time"

	"github.com/qumo-dev/gomoqt/moqt/internal/message"
	"github.com/qumo-dev/gomoqt/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newTestSendSubscribeStreamFromStream returns a sendSubscribeStream on stream
// with its response reader running, as Session.Subscribe starts it.
func newTestSendSubscribeStreamFromStream(stream transport.Stream, config *SubscribeConfig) *sendSubscribeStream {
	substr := newSendSubscribeStream(SubscribeID(1), stream, config)
	go substr.readSubscribeResponses()
	return substr
}

func TestSendSubscribeStream_SubscribeID(t *testing.T) {
	sss := newSendSubscribeStream(SubscribeID(456), &fakeQUICStream{}, &SubscribeConfig{})

	assert.Equal(t, SubscribeID(456), sss.SubscribeID())
}

func TestSendSubscribeStream_NoOkAtConstruction(t *testing.T) {
	sss := newSendSubscribeStream(SubscribeID(1), &fakeQUICStream{}, &SubscribeConfig{})

	_, ok := sss.resolvedStartOK()
	assert.False(t, ok, "no SUBSCRIBE_OK has been received at construction")
}

func TestSendSubscribeStream_TrackConfig(t *testing.T) {
	config := &SubscribeConfig{
		Priority: TrackPriority(5),
	}
	sss := newTestSendSubscribeStreamFromStream(&fakeQUICStream{}, config)

	assert.Equal(t, config, sss.TrackConfig())
}

func TestSendSubscribeStream_UpdateSubscribe_NilConfigNoOp(t *testing.T) {
	config := &SubscribeConfig{
		Priority: TrackPriority(1),
	}
	sss := newTestSendSubscribeStreamFromStream(&fakeQUICStream{}, config)

	err := sss.updateSubscribe(nil)
	assert.NoError(t, err, "updateSubscribe() should ignore nil config")
	assert.Equal(t, TrackPriority(1), sss.TrackConfig().Priority)
}

func TestSendSubscribeStream_UpdateSubscribe_EncodesWireFormat(t *testing.T) {
	config := &SubscribeConfig{Priority: TrackPriority(1)}
	mockStream := &fakeQUICStream{}
	sss := newSendSubscribeStream(SubscribeID(1), mockStream, config)

	newConfig := &SubscribeConfig{
		Priority:   TrackPriority(7),
		MaxAge:     42 * time.Millisecond,
		StartGroup: GroupSequence(10),
		EndGroup:   GroupSequence(20),
	}

	err := sss.updateSubscribe(newConfig)
	require.NoError(t, err)

	var decoded message.SubscribeUpdateMessage
	require.NoError(t, decoded.Decode(bytes.NewReader(mockStream.Written())))
	assert.Equal(t, uint8(7), decoded.SubscriberPriority)
	assert.Equal(t, uint64(42), decoded.SubscriberMaxAge)
	assert.Equal(t, uint64(10), decoded.GroupStart, "Group Start is a plain floor")
	assert.Equal(t, uint64(21), decoded.GroupEnd, "Group End is +1")
	assert.Equal(t, newConfig, sss.TrackConfig())
}

func TestSendSubscribeStream_Close(t *testing.T) {
	mockStream := &fakeQUICStream{}
	sss := newSendSubscribeStream(SubscribeID(1), mockStream, &SubscribeConfig{})

	err := sss.close()
	assert.NoError(t, err, "Close() should not return error")

	// Verify Close was called on the underlying stream
	assert.ErrorIs(t, mockStream.Context().Err(), context.Canceled)
}

func TestSendSubscribeStream_CloseWithError(t *testing.T) {
	mockStream := &fakeQUICStream{}
	sss := newSendSubscribeStream(SubscribeID(1), mockStream, &SubscribeConfig{})

	testErrCode := SubscribeErrorCodeInternal
	sss.closeWithError(testErrCode)

	// Verify CancelWrite was called on the underlying stream
	var cancelWriteErr *transport.StreamError
	require.ErrorAs(t, context.Cause(mockStream.Context()), &cancelWriteErr)
	assert.Equal(t, transport.StreamErrorCode(testErrCode), cancelWriteErr.ErrorCode)

	// Verify CancelRead was called on the underlying stream
	_, readErr := mockStream.Read(make([]byte, 1))
	var cancelReadErr *transport.StreamError
	require.ErrorAs(t, readErr, &cancelReadErr)
	assert.Equal(t, transport.StreamErrorCode(testErrCode), cancelReadErr.ErrorCode)
}

func TestSendSubscribeStream_ConcurrentUpdate(t *testing.T) {
	config := &SubscribeConfig{
		Priority: TrackPriority(1),
	}
	mockStream := &fakeQUICStream{}
	sss := newSendSubscribeStream(SubscribeID(1), mockStream, config)

	// Test concurrent updates
	var wg sync.WaitGroup
	wg.Go(func() {
		newConfig := &SubscribeConfig{
			Priority: TrackPriority(2),
		}
		err := sss.updateSubscribe(newConfig)
		if err != nil {
			t.Logf("First concurrent update failed: %v", err)
		}
	})
	wg.Go(func() {
		newConfig := &SubscribeConfig{
			Priority: TrackPriority(3),
		}
		err := sss.updateSubscribe(newConfig)
		if err != nil {
			t.Logf("Second concurrent update failed: %v", err)
		}
	})

	// Wait for both goroutines to complete
	wg.Wait()

	// Both updates should have completed without crashing
	// The final config should be one of the two updates
	finalConfig := sss.TrackConfig()
	assert.Contains(t, []TrackPriority{TrackPriority(2), TrackPriority(3)},
		finalConfig.Priority, "Final config should be from one of the updates")
}

func TestSendSubscribeStream_UpdateSubscribeWriteError(t *testing.T) {
	config := &SubscribeConfig{
		Priority: TrackPriority(1),
	}
	mockStream := &fakeQUICStream{writes: []streamResult{{Err: assert.AnError}}}
	sss := newSendSubscribeStream(SubscribeID(1), mockStream, config)

	newConfig := &SubscribeConfig{
		Priority: TrackPriority(2),
	}

	err := sss.updateSubscribe(newConfig)

	assert.ErrorIs(t, err, assert.AnError)
	assert.Equal(t, TrackPriority(1), sss.TrackConfig().Priority, "the config is kept")
	assert.Equal(t, []transport.StreamErrorCode{transport.StreamErrorCode(SubscribeErrorCodeInternal)}, mockStream.CancelWriteCodes(),
		"the subscription is cancelled")
}

func TestSendSubscribeStream_CloseAlreadyClosed(t *testing.T) {
	mockStream := &fakeQUICStream{}
	sss := newSendSubscribeStream(SubscribeID(1), mockStream, &SubscribeConfig{})

	// Close once
	err1 := sss.close()
	assert.NoError(t, err1, "first Close() should succeed")

	// Close again
	err2 := sss.close()
	assert.NoError(t, err2, "second Close() should not return error")
}
