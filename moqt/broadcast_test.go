package moqt

import (
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBroadcast_ServeTrack(t *testing.T) {
	broadcast := NewBroadcast()

	received := make(chan *TrackWriter, 1)
	err := broadcast.Register("video", TrackHandlerFunc(func(tw *TrackWriter) {
		received <- tw
	}))
	require.NoError(t, err)

	tw := &TrackWriter{TrackName: "video"}
	broadcast.ServeTrack(tw)

	select {
	case got := <-received:
		assert.Same(t, tw, got)
	case <-time.After(100 * time.Millisecond):
		t.Fatal("expected registered handler to receive track writer")
	}
}

func TestBroadcast_Remove_ClosesActiveTracks(t *testing.T) {
	broadcast := NewBroadcast()

	started := make(chan struct{})
	closed := make(chan struct{})
	done := make(chan struct{})

	err := broadcast.Register("video", TrackHandlerFunc(func(tw *TrackWriter) {
		close(started)
		<-closed
	}))
	require.NoError(t, err)

	tw := &TrackWriter{
		TrackName:    "video",
		groupManager: newGroupWriterManager(),
		onCloseTrackFunc: func() {
			close(closed)
		},
	}

	go func() {
		broadcast.ServeTrack(tw)
		close(done)
	}()

	select {
	case <-started:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("expected handler to start serving track")
	}

	assert.True(t, broadcast.Remove("video"))

	select {
	case <-done:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("expected active track to stop after handler removal")
	}
}

func TestBroadcast_Register_ReplacementClosesPreviousActiveTracks(t *testing.T) {
	broadcast := NewBroadcast()

	started := make(chan struct{})
	closed := make(chan struct{})
	oldDone := make(chan struct{})
	newCalled := make(chan *TrackWriter, 1)

	err := broadcast.Register("video", TrackHandlerFunc(func(tw *TrackWriter) {
		close(started)
		<-closed
	}))
	require.NoError(t, err)

	oldTrackWriter := &TrackWriter{
		TrackName:    "video",
		groupManager: newGroupWriterManager(),
		onCloseTrackFunc: func() {
			close(closed)
		},
	}

	go func() {
		broadcast.ServeTrack(oldTrackWriter)
		close(oldDone)
	}()

	select {
	case <-started:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("expected original handler to start serving track")
	}

	err = broadcast.Register("video", TrackHandlerFunc(func(tw *TrackWriter) {
		newCalled <- tw
	}))
	require.NoError(t, err)

	select {
	case <-oldDone:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("expected previous active track to stop after handler replacement")
	}

	newTrackWriter := &TrackWriter{TrackName: "video"}
	broadcast.ServeTrack(newTrackWriter)

	select {
	case got := <-newCalled:
		assert.Same(t, newTrackWriter, got)
	case <-time.After(100 * time.Millisecond):
		t.Fatal("expected replacement handler to receive track writer")
	}
}

func TestBroadcast_Close_Nil(t *testing.T) {
	var broadcast *Broadcast

	assert.NotPanics(t, broadcast.Close)
}

func TestBroadcast_Close(t *testing.T) {
	broadcast := NewBroadcast()

	videoClosed := make(chan struct{})
	audioClosed := make(chan struct{})

	videoStarted := make(chan struct{})
	audioStarted := make(chan struct{})

	err := broadcast.Register("video", TrackHandlerFunc(func(tw *TrackWriter) {
		close(videoStarted)
		<-videoClosed
	}))
	require.NoError(t, err)

	err = broadcast.Register("audio", TrackHandlerFunc(func(tw *TrackWriter) {
		close(audioStarted)
		<-audioClosed
	}))
	require.NoError(t, err)

	videoTW := &TrackWriter{
		TrackName:    "video",
		groupManager: newGroupWriterManager(),
		onCloseTrackFunc: func() {
			close(videoClosed)
		},
	}
	audioTW := &TrackWriter{
		TrackName:    "audio",
		groupManager: newGroupWriterManager(),
		onCloseTrackFunc: func() {
			close(audioClosed)
		},
	}

	videoDone := make(chan struct{})
	audioDone := make(chan struct{})

	go func() {
		broadcast.ServeTrack(videoTW)
		close(videoDone)
	}()
	go func() {
		broadcast.ServeTrack(audioTW)
		close(audioDone)
	}()

	select {
	case <-videoStarted:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("expected video handler to start")
	}
	select {
	case <-audioStarted:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("expected audio handler to start")
	}

	broadcast.Close()

	select {
	case <-videoDone:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("expected video track to stop after Close")
	}
	select {
	case <-audioDone:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("expected audio track to stop after Close")
	}

	assert.Equal(t, reflect.ValueOf(NotFoundTrackHandler).Pointer(), reflect.ValueOf(broadcast.Handler("video")).Pointer())
	assert.Equal(t, reflect.ValueOf(NotFoundTrackHandler).Pointer(), reflect.ValueOf(broadcast.Handler("audio")).Pointer())
}

func TestBroadcast_Remove(t *testing.T) {
	dummyHandler := TrackHandlerFunc(func(*TrackWriter) {})

	tests := map[string]struct {
		broadcast *Broadcast
		setup     func(*Broadcast)
		trackName TrackName
		want      bool
	}{
		"nil broadcast": {
			broadcast: nil,
			trackName: "video",
			want:      false,
		},
		"empty track name": {
			broadcast: NewBroadcast(),
			trackName: "",
			want:      false,
		},
		"track not found": {
			broadcast: NewBroadcast(),
			trackName: "audio",
			want:      false,
		},
		"track removed successfully": {
			broadcast: NewBroadcast(),
			setup: func(b *Broadcast) {
				_ = b.Register("video", dummyHandler)
			},
			trackName: "video",
			want:      true,
		},
		"multiple removes of same track": {
			broadcast: NewBroadcast(),
			setup: func(b *Broadcast) {
				_ = b.Register("video", dummyHandler)
				b.Remove("video")
			},
			trackName: "video",
			want:      false,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if tt.setup != nil {
				tt.setup(tt.broadcast)
			}
			got := tt.broadcast.Remove(tt.trackName)
			assert.Equal(t, tt.want, got)

			if got {
				assert.Equal(t, reflect.ValueOf(NotFoundTrackHandler).Pointer(), reflect.ValueOf(tt.broadcast.Handler(tt.trackName)).Pointer())
			}
		})
	}
}

func TestBroadcast_Register(t *testing.T) {
	dummyHandler := TrackHandlerFunc(func(*TrackWriter) {})
	var nilMux *TrackMux

	tests := map[string]struct {
		broadcast *Broadcast
		trackName TrackName
		handler   TrackHandler
		wantErr   string
	}{
		"valid registration": {
			broadcast: NewBroadcast(),
			trackName: "video",
			handler:   dummyHandler,
		},
		"valid registration zero value": {
			broadcast: &Broadcast{},
			trackName: "video",
			handler:   dummyHandler,
		},
		"nil broadcast": {
			broadcast: nil,
			trackName: "video",
			handler:   dummyHandler,
			wantErr:   "moqt: nil broadcast",
		},
		"empty track name": {
			broadcast: NewBroadcast(),
			trackName: "",
			handler:   dummyHandler,
			wantErr:   "moqt: track name is required",
		},
		"nil handler": {
			broadcast: NewBroadcast(),
			trackName: "video",
			handler:   nil,
			wantErr:   "moqt: track handler cannot be nil",
		},
		"typed nil handler func": {
			broadcast: NewBroadcast(),
			trackName: "video",
			handler:   TrackHandlerFunc(nil),
			wantErr:   "moqt: track handler function cannot be nil",
		},
		"typed nil TrackMux": {
			broadcast: NewBroadcast(),
			trackName: "video",
			handler:   nilMux,
			wantErr:   "moqt: track handler TrackMux cannot be nil",
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			err := tt.broadcast.Register(tt.trackName, tt.handler)
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			_, found := tt.broadcast.TrackInfo("", tt.trackName)
			assert.True(t, found, "the registered track is served")
		})
	}
}
