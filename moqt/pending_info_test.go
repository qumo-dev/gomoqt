package moqt

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"testing"
	"testing/synctest"
	"time"

	"github.com/qumo-dev/gomoqt/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// oneFrame is a group stream's bytes: one frame at 90000 units, body "a".
func oneFrame(tb testing.TB) []byte {
	tb.Helper()
	var buf bytes.Buffer
	f := NewFrame(1)
	f.Timestamp = time.Second
	_, err := f.Write([]byte("a"))
	require.NoError(tb, err)
	require.NoError(tb, (&frameCodec{scale: 90_000}).encode(&buf, f))
	return buf.Bytes()
}

// waitingReader is a reader of data whose TRACK_INFO has not been answered.
func waitingReader(data ...streamResult) (*GroupReader, *pendingInfo, *fakeQUICReceiveStream) {
	stream := &fakeQUICReceiveStream{reads: data}
	p := &pendingInfo{done: make(chan struct{})}
	gr := newGroupReader(1, stream, nil)
	gr.info = p
	return gr, p, stream
}

func TestGroupReader_ReadFrame_WaitsForTrackInfo(t *testing.T) {
	data := oneFrame(t)
	synctest.Test(t, func(t *testing.T) {
		gr, p, _ := waitingReader(streamResult{Data: data}, streamResult{Err: io.EOF})
		time.AfterFunc(time.Minute, func() {
			p.info = &PublishInfo{Timescale: 90_000}
			close(p.done)
		})
		start := time.Now()
		f := NewFrame(1)

		require.NoError(t, gr.ReadFrame(f))

		assert.Equal(t, time.Minute, time.Since(start))
		assert.Equal(t, time.Second, f.Timestamp, "read in the track's timescale")
	})
}

func TestGroupReader_ReadFrame_WaitEnds(t *testing.T) {
	data := oneFrame(t)
	refused := errors.New("refused")
	cases := map[string]struct {
		data []streamResult
		do   func(*GroupReader, *pendingInfo)
		want error
		at   time.Duration
	}{
		"deadline set before": {
			data: []streamResult{{Data: data}},
			do:   func(gr *GroupReader, _ *pendingInfo) { _ = gr.SetReadDeadline(time.Now().Add(time.Second)) },
			want: os.ErrDeadlineExceeded, at: time.Second,
		},
		"deadline set while waiting": {
			data: []streamResult{{Data: data}},
			do: func(gr *GroupReader, _ *pendingInfo) {
				time.AfterFunc(time.Second, func() { _ = gr.SetReadDeadline(time.Now()) })
			},
			want: os.ErrDeadlineExceeded, at: time.Second,
		},
		"no TRACK_INFO": {
			data: []streamResult{{Data: data}},
			do: func(_ *GroupReader, p *pendingInfo) {
				time.AfterFunc(time.Second, func() { p.err = refused; close(p.done) })
			},
			want: refused, at: time.Second,
		},
		"no TRACK_INFO for a group that ended empty": {
			data: []streamResult{{Err: io.EOF}},
			do:   func(_ *GroupReader, p *pendingInfo) { p.err = refused; close(p.done) },
			want: io.EOF,
		},
	}
	for name, tt := range cases {
		t.Log(name) // t.Run is not supported in a bubble
		synctest.Test(t, func(t *testing.T) {
			gr, p, _ := waitingReader(tt.data...)
			start := time.Now()
			tt.do(gr, p)

			err := gr.ReadFrame(NewFrame(1))

			assert.ErrorIs(t, err, tt.want)
			assert.Equal(t, tt.at, time.Since(start))
		})
	}
}

// Cancelling the group ends the wait, with the cancellation as the error.
func TestGroupReader_ReadFrame_CancelledWhileWaiting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gr, _, _ := waitingReader(streamResult{Block: true})
		time.AfterFunc(time.Second, func() { gr.CancelRead(SubscribeCanceledErrorCode) })
		start := time.Now()

		err := gr.ReadFrame(NewFrame(1))

		var groupErr *GroupError
		require.ErrorAs(t, err, &groupErr)
		assert.Equal(t, time.Second, time.Since(start))
	})
}

// A group the publisher reset says why, also when TRACK_INFO was refused.
func TestGroupReader_ReadFrame_ResetBeforeTrackInfo(t *testing.T) {
	reset := &transport.StreamError{ErrorCode: transport.StreamErrorCode(UnauthorizedGroupErrorCode), Remote: true}
	gr, p, _ := waitingReader(streamResult{Err: reset})
	p.err = errors.New("refused")
	close(p.done)

	err := gr.ReadFrame(NewFrame(1))

	var groupErr *GroupError
	require.ErrorAs(t, err, &groupErr)
	assert.Equal(t, UnauthorizedGroupErrorCode, groupErr.GroupErrorCode())
}

// publishTimes publishes one group of frames at the given timestamps on a track
// whose timescale is scale.
type publishTimes struct {
	times []time.Duration
	scale uint64
	found bool
}

func (p publishTimes) TrackInfo(TrackName) (PublishInfo, bool) {
	return PublishInfo{Timescale: p.scale, MaxAge: 1500 * time.Microsecond}, p.found
}

func (p publishTimes) ServeTrack(tw *TrackWriter) {
	gw, err := tw.OpenGroup(tw.Context())
	if err != nil {
		return
	}
	for _, ts := range p.times {
		f := NewFrame(1)
		f.Timestamp = ts
		if gw.WriteFrame(f) != nil {
			return
		}
	}
	if gw.Close() != nil {
		return
	}
	<-tw.Context().Done()
}

// Timestamps cross a session as the publisher set them, to the precision of the
// track's timescale.
func TestSession_Subscribe_Timestamps(t *testing.T) {
	tests := map[string]struct {
		scale uint64
		send  []time.Duration
		want  []time.Duration
	}{
		"default is microseconds": {send: []time.Duration{time.Hour, 33_333_333}, want: []time.Duration{time.Hour, 33_333 * time.Microsecond}},
		"milliseconds":            {scale: 1000, send: []time.Duration{1_600_000, 0}, want: []time.Duration{2 * time.Millisecond, 0}},
		"audio samples":           {scale: 48_000, send: []time.Duration{MediaTime(1, 48_000), MediaTime(172_800_001, 48_000)}, want: []time.Duration{MediaTime(1, 48_000), MediaTime(172_800_001, 48_000)}},
		"nanoseconds":             {scale: 1_000_000_000, send: []time.Duration{1, 7}, want: []time.Duration{1, 7}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			mux := NewTrackMux(0)
			mux.Publish(ctx, "/live", publishTimes{times: tt.send, scale: tt.scale, found: true})
			sess := dialRedirectServer(t, ctx, "moqt", startRedirectServer(t, mux, nil), nil, NewTrackMux(0))

			tr, err := sess.Subscribe(ctx, "/live", "t", &SubscribeConfig{MaxAge: time.Second})
			require.NoError(t, err)
			gr, err := tr.AcceptGroup(ctx)
			require.NoError(t, err)
			var got []time.Duration
			for f := range gr.Frames(NewFrame(1)) {
				got = append(got, f.Timestamp)
			}

			assert.Equal(t, tt.want, got)
			info, err := sess.TrackInfo(ctx, "/live", "t")
			require.NoError(t, err)
			assert.Equal(t, time.Millisecond, info.MaxAge, "a part of a millisecond is truncated")
		})
	}
}

// A subscription whose TRACK_INFO the publisher refuses ends: its timestamps
// cannot be read.
func TestSession_Subscribe_WithoutTrackInfo(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	mux := NewTrackMux(0)
	mux.Publish(ctx, "/live", publishTimes{times: []time.Duration{0}, found: false})
	sess := dialRedirectServer(t, ctx, "moqt", startRedirectServer(t, mux, nil), nil, NewTrackMux(0))
	tr, err := sess.Subscribe(ctx, "/live", "t", nil)
	require.NoError(t, err)

	for err == nil {
		_, err = tr.AcceptGroup(ctx)
	}

	var subErr *SubscribeError
	require.ErrorAs(t, err, &subErr)
	assert.Equal(t, SubscribeErrorCodeNotFound, subErr.SubscribeErrorCode())
	assert.ErrorContains(t, err, "TRACK_INFO")
}

// A track whose TRACK_INFO cannot be sent is not served either: its
// subscription is refused, not torn down after it started.
func TestSession_Subscribe_TrackInfoCannotBeSent(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	mux := NewTrackMux(0)
	mux.Publish(ctx, "/live", publishTimes{times: []time.Duration{0}, scale: maxTimescale + 1, found: true})
	sess := dialRedirectServer(t, ctx, "moqt", startRedirectServer(t, mux, nil), nil, NewTrackMux(0))

	_, err := sess.Subscribe(ctx, "/live", "t", nil)

	var subErr *SubscribeError
	require.ErrorAs(t, err, &subErr)
	assert.Equal(t, SubscribeErrorCodeInternal, subErr.SubscribeErrorCode())
}
