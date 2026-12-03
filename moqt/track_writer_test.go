package moqt

import (
	"bytes"
	"context"
	"testing"

	"github.com/qumo-dev/gomoqt/moqt/internal/message"
	"github.com/qumo-dev/gomoqt/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newTrackWriterDropTestSender returns a TrackWriter whose subscribe stream
// writes into the returned buffer.
func newTrackWriterDropTestSender(t *testing.T) (*TrackWriter, *bytes.Buffer) {
	t.Helper()

	var buf bytes.Buffer
	mockStream := &fakeQUICStream{writeTo: &buf}

	substr := newReceiveSubscribeStream(SubscribeID(1), mockStream, &SubscribeConfig{})

	openUniStreamFunc := func(_ context.Context) (transport.SendStream, error) {
		mockSendStream := &fakeQUICSendStream{}
		return mockSendStream, nil
	}

	return newTrackWriter("/broadcastpath", "trackname", substr, openUniStreamFunc, func() {}), &buf
}

// newRangeTestWriter returns a TrackWriter serving config, and the group
// streams it opens.
func newRangeTestWriter(t *testing.T, config *SubscribeConfig) (*TrackWriter, *[]*fakeQUICSendStream) {
	t.Helper()
	var opened []*fakeQUICSendStream
	substr := newReceiveSubscribeStream(SubscribeID(3), &fakeQUICStream{}, config)
	open := func(context.Context) (transport.SendStream, error) {
		s := &fakeQUICSendStream{}
		opened = append(opened, s)
		return s, nil
	}
	return newTrackWriter("/live", "video", substr, open, func() {}), &opened
}

func TestTrackWriter_OpenGroup_ContextCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	substr := newReceiveSubscribeStream(SubscribeID(1), &fakeQUICStream{parentCtx: ctx}, &SubscribeConfig{})
	open := func(context.Context) (transport.SendStream, error) {
		t.Fatal("no stream is opened on a cancelled subscription")
		return nil, nil
	}
	sender := newTrackWriter("/broadcastpath", "trackname", substr, open, func() {})

	group, err := sender.OpenGroup(context.Background())

	assert.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, group)
}

func TestTrackWriter_OpenGroup_OpenStreamError(t *testing.T) {
	open := func(context.Context) (transport.SendStream, error) {
		return nil, assert.AnError
	}
	substr := newReceiveSubscribeStream(SubscribeID(1), &fakeQUICStream{}, &SubscribeConfig{})
	sender := newTrackWriter("/broadcastpath", "trackname", substr, open, func() {})

	group, err := sender.OpenGroup(context.Background())

	assert.ErrorIs(t, err, assert.AnError)
	assert.Nil(t, group)
}

func TestTrackWriter_OpenGroup_SetsPriority(t *testing.T) {
	sender, opened := newRangeTestWriter(t, &SubscribeConfig{Priority: 200})

	_, err := sender.OpenGroup(context.Background())
	require.NoError(t, err)

	wantUrgency, wantIncremental := urgencyFor(200)
	gotUrgency, gotIncremental, ok := (*opened)[0].LastPriority()
	assert.True(t, ok, "SetPriority should have been called")
	assert.Equal(t, wantUrgency, gotUrgency)
	assert.Equal(t, wantIncremental, gotIncremental)
}

func TestTrackWriter_Close(t *testing.T) {
	substr := newReceiveSubscribeStream(SubscribeID(1), &fakeQUICStream{}, &SubscribeConfig{})
	open := func(context.Context) (transport.SendStream, error) {
		return &fakeQUICSendStream{}, nil
	}
	var onCloseTrackCalled bool
	sender := newTrackWriter("/broadcastpath", "trackname", substr, open, func() {
		onCloseTrackCalled = true
	})

	require.NoError(t, sender.Close())

	assert.True(t, onCloseTrackCalled, "onCloseTrack should be called")
	group, err := sender.OpenGroup(context.Background())
	assert.ErrorIs(t, err, context.Canceled, "no group opens on the closed subscription")
	assert.Nil(t, group)
}

func TestTrackWriter_Close_EndsOpenGroups(t *testing.T) {
	sender, opened := newRangeTestWriter(t, &SubscribeConfig{})
	_, err := sender.OpenGroup(context.Background())
	require.NoError(t, err)

	require.NoError(t, sender.Close())

	stream := (*opened)[0]
	assert.ErrorIs(t, stream.Context().Err(), context.Canceled, "the open group's stream is closed")
	assert.Empty(t, stream.CancelWriteCodes(), "the open group ends cleanly, not reset")
}

func TestTrackWriter_CloseWithError(t *testing.T) {
	var groupStreams []*fakeQUICSendStream
	open := func(context.Context) (transport.SendStream, error) {
		stream := &fakeQUICSendStream{}
		groupStreams = append(groupStreams, stream)
		return stream, nil
	}
	subStream := &fakeQUICStream{}
	substr := newReceiveSubscribeStream(SubscribeID(1), subStream, &SubscribeConfig{})
	var onCloseTrackCalled bool
	sender := newTrackWriter("/broadcastpath", "trackname", substr, open, func() {
		onCloseTrackCalled = true
	})
	for range 2 {
		_, err := sender.OpenGroup(context.Background())
		require.NoError(t, err)
	}

	sender.CloseWithError(SubscribeErrorCodeNotFound)

	assert.True(t, onCloseTrackCalled, "onCloseTrack should be called")
	internal := []transport.StreamErrorCode{transport.StreamErrorCode(InternalGroupErrorCode)}
	for i, s := range groupStreams {
		assert.Equal(t, internal, s.CancelWriteCodes(), "group %d is cancelled as internal", i)
	}
	code := []transport.StreamErrorCode{transport.StreamErrorCode(SubscribeErrorCodeNotFound)}
	assert.Equal(t, code, subStream.CancelReadCodes(), "the subscribe stream's read side carries the code")
	assert.Equal(t, code, subStream.CancelWriteCodes(), "the subscribe stream's write side carries the code")
}

// OpenGroup racing Close either completes before Close or finds the
// subscription closed; run with -race.
func TestTrackWriter_OpenWhileClose(t *testing.T) {
	sender, _ := newRangeTestWriter(t, &SubscribeConfig{})

	opened := make(chan error, 1)
	go func() {
		_, err := sender.OpenGroup(context.Background())
		opened <- err
	}()
	require.NoError(t, sender.Close())

	if err := <-opened; err != nil {
		assert.ErrorIs(t, err, context.Canceled)
	}
}

func TestTrackWriter_TrackConfig(t *testing.T) {
	sender, _ := newRangeTestWriter(t, &SubscribeConfig{Priority: 7})

	assert.Equal(t, TrackPriority(7), sender.TrackConfig().Priority)
}

func TestTrackWriter_TrackConfig_NilSubscribeStream(t *testing.T) {
	w := &TrackWriter{}

	assert.Equal(t, &SubscribeConfig{}, w.TrackConfig())
}

func TestTrackWriter_OpenGroup_AutoIncrement(t *testing.T) {
	sender, _ := newRangeTestWriter(t, &SubscribeConfig{})

	for _, want := range []GroupSequence{1, 2, 3} {
		group, err := sender.OpenGroup(context.Background())
		require.NoError(t, err)
		assert.Equal(t, want, group.GroupSequence())
	}
}

func TestTrackWriter_SkipGroups(t *testing.T) {
	sender, _ := newRangeTestWriter(t, &SubscribeConfig{})

	// First group
	group1, err := sender.OpenGroup(context.Background())
	assert.NoError(t, err)
	assert.Equal(t, GroupSequence(1), group1.GroupSequence())

	// Skip 3 groups (2, 3, 4)
	sender.SkipGroups(3)

	// Next group should be 5
	group2, err := sender.OpenGroup(context.Background())
	assert.NoError(t, err)
	assert.Equal(t, GroupSequence(5), group2.GroupSequence())

	// Skip 1 group (6)
	sender.SkipGroups(1)

	// Next should be 7
	group3, err := sender.OpenGroup(context.Background())
	assert.NoError(t, err)
	assert.Equal(t, GroupSequence(7), group3.GroupSequence())
}

func TestTrackWriter_DropGroups(t *testing.T) {
	sender, buf := newTrackWriterDropTestSender(t)

	err := sender.DropGroups(SubscribeDrop{
		StartGroup: 2,
		EndGroup:   4,
		ErrorCode:  SubscribeErrorCodeInternal,
	})
	require.NoError(t, err)

	// Read type prefix for SUBSCRIBE_OK
	okType, err := buf.ReadByte()
	require.NoError(t, err)
	assert.Equal(t, byte(message.MessageTypeSubscribeOk), okType)

	// A drop before any response resolves the start group past the dropped
	// range via SUBSCRIBE_OK; no explicit SUBSCRIBE_DROP is sent for a
	// leading range.
	var okMsg message.SubscribeOkMessage
	require.NoError(t, okMsg.Decode(buf))
	assert.Equal(t, uint64(5), okMsg.Group)
	assert.Zero(t, buf.Len(), "no SUBSCRIBE_DROP should follow for a leading range")
}

func TestTrackWriter_DropNextGroups(t *testing.T) {
	sender, buf := newTrackWriterDropTestSender(t)

	group, err := sender.OpenGroup(context.Background())
	require.NoError(t, err)
	require.Equal(t, GroupSequence(1), group.GroupSequence())

	err = sender.DropNextGroups(3, SubscribeErrorCodeInternal)
	require.NoError(t, err)

	group2, err := sender.OpenGroup(context.Background())
	require.NoError(t, err)
	require.Equal(t, GroupSequence(5), group2.GroupSequence())

	// Read type prefix for SUBSCRIBE_OK
	okType, err := buf.ReadByte()
	require.NoError(t, err)
	assert.Equal(t, byte(message.MessageTypeSubscribeOk), okType)

	var okMsg message.SubscribeOkMessage
	require.NoError(t, okMsg.Decode(buf))
	assert.Equal(t, uint64(1), okMsg.Group)

	// Read type prefix for SUBSCRIBE_DROP
	dropType, err := buf.ReadByte()
	require.NoError(t, err)
	assert.Equal(t, byte(message.MessageTypeSubscribeDrop), dropType)

	// SUBSCRIBE_DROP carries plain absolute sequences.
	var dropMsg message.SubscribeDropMessage
	require.NoError(t, dropMsg.Decode(buf))
	assert.Equal(t, uint64(2), dropMsg.GroupStart)
	assert.Equal(t, uint64(4), dropMsg.GroupEnd)
}

func TestTrackWriter_OpenGroupAt_AdvancesCounter(t *testing.T) {
	sender, _ := newRangeTestWriter(t, &SubscribeConfig{})

	// Open some groups first
	g1, err := sender.OpenGroup(context.Background())
	assert.NoError(t, err)
	assert.Equal(t, GroupSequence(1), g1.GroupSequence())

	// OpenGroupAt at a lower sequence than current counter should still work
	// but not reduce the counter
	g2, err := sender.OpenGroupAt(context.Background(), GroupSequence(1))
	assert.NoError(t, err)
	assert.Equal(t, GroupSequence(1), g2.GroupSequence())

	// Next OpenGroup is 2 (counter stayed at 1, Add(1) → 2)
	g3, err := sender.OpenGroup(context.Background())
	assert.NoError(t, err)
	assert.Equal(t, GroupSequence(2), g3.GroupSequence())

	// OpenGroupAt at a high sequence advances counter to 100
	g4, err := sender.OpenGroupAt(context.Background(), GroupSequence(100))
	assert.NoError(t, err)
	assert.Equal(t, GroupSequence(100), g4.GroupSequence())

	// counter is now 100, Add(1) → 101
	g5, err := sender.OpenGroup(context.Background())
	assert.NoError(t, err)
	assert.Equal(t, GroupSequence(101), g5.GroupSequence())
}

func TestTrackWriter_FirstOpenGroupSendsSubscribeOk(t *testing.T) {
	sender, buf := newTrackWriterDropTestSender(t)

	group, err := sender.OpenGroup(context.Background())
	require.NoError(t, err)
	require.Equal(t, GroupSequence(1), group.GroupSequence())

	// Read SUBSCRIBE_OK from buffer: the first opened group resolves the
	// subscription's absolute start group.
	okType, err := buf.ReadByte()
	require.NoError(t, err)
	assert.Equal(t, byte(message.MessageTypeSubscribeOk), okType)

	var okMsg message.SubscribeOkMessage
	require.NoError(t, okMsg.Decode(buf))
	assert.Equal(t, uint64(1), okMsg.Group)
}

func TestTrackWriter_ReadUpdate(t *testing.T) {
	// A SUBSCRIBE_UPDATE waiting on the subscribe stream is returned by
	// ReadUpdate and applied to the track's config.
	buf := &bytes.Buffer{}
	require.NoError(t, message.SubscribeUpdateMessage{SubscriberPriority: 9}.Encode(buf))
	substr := newReceiveSubscribeStream(SubscribeID(1), &fakeQUICStream{readFrom: buf}, &SubscribeConfig{})
	sender := newTrackWriter("/broadcastpath", "trackname", substr, nil, func() {})

	got, err := sender.ReadUpdate()
	require.NoError(t, err)
	assert.Equal(t, TrackPriority(9), got.Priority)
	assert.Equal(t, TrackPriority(9), sender.TrackConfig().Priority)
}

// A TrackWriter with no subscribe stream returns a terminal error, so a
// caller's update loop exits rather than spinning.
func TestTrackWriter_ReadUpdate_NilSubscribeStream(t *testing.T) {
	w := &TrackWriter{}
	got, err := w.ReadUpdate()
	assert.ErrorIs(t, err, ErrClosedSession)
	assert.Nil(t, got)
}

func TestTrackWriter_DropGroups_InvalidRange(t *testing.T) {
	tests := map[string]SubscribeDrop{
		"start after end":     {StartGroup: 10, EndGroup: 5},
		"start at group zero": {StartGroup: MinGroupSequence, EndGroup: 5},
		"end at group zero":   {StartGroup: 3, EndGroup: MinGroupSequence},
	}
	for name, drop := range tests {
		t.Run(name, func(t *testing.T) {
			sender, buf := newTrackWriterDropTestSender(t)

			err := sender.DropGroups(drop)

			assert.ErrorContains(t, err, "invalid drop range")
			assert.Zero(t, buf.Len(), "nothing is sent")
		})
	}
}

func TestTrackWriter_DropNextGroups_Zero(t *testing.T) {
	sender, buf := newTrackWriterDropTestSender(t)

	err := sender.DropNextGroups(0, SubscribeErrorCodeInternal)

	assert.NoError(t, err)
	assert.Zero(t, buf.Len(), "nothing is sent")
}

func TestTrackWriter_DropGroups_ContextCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	substr := newReceiveSubscribeStream(SubscribeID(1), &fakeQUICStream{parentCtx: ctx}, &SubscribeConfig{})
	sender := newTrackWriter("/broadcastpath", "trackname", substr, nil, func() {})

	err := sender.DropGroups(SubscribeDrop{
		StartGroup: 2,
		EndGroup:   4,
		ErrorCode:  SubscribeErrorCodeInternal,
	})
	assert.ErrorIs(t, err, context.Canceled)
}

func TestTrackWriter_OpenGroup_GroupErrorStreamWriteFailures(t *testing.T) {
	// A transport.StreamError from the group stream's writes must surface as a
	// *GroupError wrapping it, from both encode sites in openGroupWithSequence.
	newSender := func(writes []streamResult) *TrackWriter {
		mockStream := &fakeQUICStream{}
		substr := newReceiveSubscribeStream(SubscribeID(1), mockStream, &SubscribeConfig{})

		openUniStreamFunc := func(_ context.Context) (transport.SendStream, error) {
			return &fakeQUICSendStream{writes: writes}, nil
		}

		return newTrackWriter("/broadcastpath", "trackname", substr, openUniStreamFunc, func() {})
	}

	t.Run("stream type encode fails", func(t *testing.T) {
		streamErr := &transport.StreamError{StreamID: 4, ErrorCode: 7, Remote: true}
		sender := newSender([]streamResult{{Err: streamErr}})

		group, err := sender.OpenGroup(context.Background())
		assert.Nil(t, group)

		var groupErr *GroupError
		require.ErrorAs(t, err, &groupErr)
		assert.Same(t, streamErr, groupErr.StreamError)
	})

	t.Run("group header encode fails", func(t *testing.T) {
		streamErr := &transport.StreamError{StreamID: 5, ErrorCode: 7, Remote: true}
		sender := newSender([]streamResult{
			{},               // stream-type prefix write succeeds...
			{Err: streamErr}, // ...group header write fails
		})

		group, err := sender.OpenGroup(context.Background())
		assert.Nil(t, group)

		var groupErr *GroupError
		require.ErrorAs(t, err, &groupErr)
		assert.Same(t, streamErr, groupErr.StreamError)
	})
}

func TestTrackWriter_OpenGroupAt_Range(t *testing.T) {
	tests := map[string]struct {
		config  SubscribeConfig
		seq     GroupSequence
		wantErr error
	}{
		"no floor":             {config: SubscribeConfig{}, seq: 0},
		"at the floor":         {config: SubscribeConfig{StartGroup: 5}, seq: 5},
		"below the floor":      {config: SubscribeConfig{StartGroup: 5}, seq: 4, wantErr: ErrGroupOutOfRange},
		"at the end group":     {config: SubscribeConfig{EndGroup: 9}, seq: 9},
		"past the end group":   {config: SubscribeConfig{EndGroup: 9}, seq: 10, wantErr: ErrGroupOutOfRange},
		"unbounded end, large": {config: SubscribeConfig{}, seq: 1 << 40},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			w, opened := newRangeTestWriter(t, &tt.config)

			gw, err := w.OpenGroupAt(context.Background(), tt.seq)
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
				assert.Nil(t, gw)
				assert.Empty(t, *opened, "nothing is opened for a refused group")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.seq, gw.GroupSequence())
		})
	}
}

func TestTrackWriter_OpenGroupAt_FrameStart(t *testing.T) {
	tests := map[string]struct {
		config         SubscribeConfig
		seq            GroupSequence
		wantFrameStart uint64
		wantFrameEnd   uint64
	}{
		"start group from a frame":      {config: SubscribeConfig{StartGroup: 5, startFrame: 15}, seq: 5, wantFrameStart: 15},
		"a later group is whole":        {config: SubscribeConfig{StartGroup: 5, startFrame: 15}, seq: 6},
		"end group up to a frame":       {config: SubscribeConfig{EndGroup: 8, endFrame: 4}, seq: 8, wantFrameEnd: 4},
		"an earlier group is whole":     {config: SubscribeConfig{EndGroup: 8, endFrame: 4}, seq: 7},
		"start and end in one group":    {config: SubscribeConfig{StartGroup: 3, startFrame: 2, EndGroup: 3, endFrame: 6}, seq: 3, wantFrameStart: 2, wantFrameEnd: 6},
		"no frame bounds, whole groups": {config: SubscribeConfig{StartGroup: 3, EndGroup: 3}, seq: 3},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			w, opened := newRangeTestWriter(t, &tt.config)

			gw, err := w.OpenGroupAt(context.Background(), tt.seq)
			require.NoError(t, err)

			assert.Equal(t, tt.wantFrameStart, gw.frameStart)
			assert.Equal(t, tt.wantFrameEnd, gw.frameEnd)

			r := bytes.NewReader((*opened)[0].Written())
			var st message.StreamType
			require.NoError(t, st.Decode(r))
			var gm message.GroupMessage
			require.NoError(t, gm.Decode(r))
			assert.Equal(t, uint64(tt.seq), gm.GroupSequence)
			assert.Equal(t, tt.wantFrameStart, gm.FrameStart, "GROUP carries the stream's first frame index")
		})
	}
}

func TestTrackWriter_Close_EndGroup(t *testing.T) {
	tests := map[string]struct {
		open    func(*TrackWriter) error
		wantEnd uint64
		wantOK  bool
	}{
		"no group produced": {
			open:    func(*TrackWriter) error { return nil },
			wantEnd: 0,
		},
		"only group 0": {
			open: func(w *TrackWriter) error {
				gw, err := w.OpenGroupAt(context.Background(), 0)
				if err != nil {
					return err
				}
				return gw.Close()
			},
			wantEnd: 1,
			wantOK:  true,
		},
		"groups 1 to 3 by OpenGroupAt": {
			open: func(w *TrackWriter) error {
				for _, seq := range []GroupSequence{1, 2, 3} {
					gw, err := w.OpenGroupAt(context.Background(), seq)
					if err != nil {
						return err
					}
					if err := gw.Close(); err != nil {
						return err
					}
				}
				return nil
			},
			wantEnd: 4,
			wantOK:  true,
		},
		"groups 1 and 2": {
			open: func(w *TrackWriter) error {
				for range 2 {
					gw, err := w.OpenGroup(context.Background())
					if err != nil {
						return err
					}
					if err := gw.Close(); err != nil {
						return err
					}
				}
				return nil
			},
			wantEnd: 3,
			wantOK:  true,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			sender, buf := newTrackWriterDropTestSender(t)
			require.NoError(t, tt.open(sender))
			require.NoError(t, sender.Close())

			r := bytes.NewReader(buf.Bytes())
			resp, err := readSubscribeResponse(r)
			require.NoError(t, err)
			if tt.wantOK {
				require.NotNil(t, resp.ok)
				resp, err = readSubscribeResponse(r)
				require.NoError(t, err)
			}
			require.NotNil(t, resp.end, "SUBSCRIBE_END follows")
			assert.Equal(t, tt.wantEnd, resp.end.Group)
		})
	}
}
