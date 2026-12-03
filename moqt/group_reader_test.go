package moqt

import (
	"bytes"
	"io"
	"testing"
	"time"

	"github.com/qumo-dev/gomoqt/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// encodedFrames returns payloads encoded as consecutive frames of one group.
func encodedFrames(tb testing.TB, payloads ...string) []byte {
	tb.Helper()
	var buf bytes.Buffer
	for _, p := range payloads {
		f := NewFrame(len(p))
		_, _ = f.Write([]byte(p))
		require.NoError(tb, f.encode(&buf, 0))
	}
	return buf.Bytes()
}

func TestGroupReader_GroupSequence(t *testing.T) {
	rgs := newGroupReader(GroupSequence(123), &fakeQUICReceiveStream{}, nil)

	assert.Equal(t, GroupSequence(123), rgs.GroupSequence())
}

func TestGroupReader_ReadFrame(t *testing.T) {
	stream := &fakeQUICReceiveStream{reads: []streamResult{{Data: encodedFrames(t, "test data")}}}
	rgs := newGroupReader(123, stream, nil)

	frame := NewFrame(0)
	require.NoError(t, rgs.ReadFrame(frame))

	assert.Equal(t, []byte("test data"), frame.Body())
}

func TestGroupReader_ReadFrame_EOF(t *testing.T) {
	rgs := newGroupReader(GroupSequence(123), &fakeQUICReceiveStream{}, nil)

	err := rgs.ReadFrame(NewFrame(0))

	assert.Equal(t, io.EOF, err, "io.EOF itself, the clean end of the group")
}

func TestGroupReader_ReadFrame_StreamError(t *testing.T) {
	strErr := &transport.StreamError{StreamID: 123, ErrorCode: transport.StreamErrorCode(ExpiredGroupErrorCode)}
	stream := &fakeQUICReceiveStream{reads: []streamResult{{Err: strErr}}}
	rgs := newGroupReader(123, stream, nil)

	err := rgs.ReadFrame(NewFrame(0))

	var groupErr *GroupError
	require.ErrorAs(t, err, &groupErr)
	assert.Equal(t, ExpiredGroupErrorCode, groupErr.GroupErrorCode())
}

func TestGroupReader_ReadFrame_OtherError(t *testing.T) {
	stream := &fakeQUICReceiveStream{reads: []streamResult{{Err: assert.AnError}}}
	rgs := newGroupReader(123, stream, nil)

	err := rgs.ReadFrame(NewFrame(0))

	assert.ErrorIs(t, err, assert.AnError)
}

func TestGroupReader_ReadFrame_NilFramePanics(t *testing.T) {
	rgs := newGroupReader(123, &fakeQUICReceiveStream{}, nil)

	assert.PanicsWithValue(t, "nil frame", func() {
		_ = rgs.ReadFrame(nil)
	})
}

func TestGroupReader_CancelRead(t *testing.T) {
	tests := map[string]struct {
		withManager bool
	}{
		"without manager": {withManager: false},
		"with manager":    {withManager: true},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			stream := &fakeQUICReceiveStream{}
			var mgr *groupReaderManager
			if tt.withManager {
				mgr = newGroupReaderManager()
			}
			rgs := newGroupReader(GroupSequence(123), stream, mgr)
			if tt.withManager {
				require.Contains(t, mgr.activeGroups, rgs)
			}

			rgs.CancelRead(ExpiredGroupErrorCode)

			assert.Equal(t, []transport.StreamErrorCode{transport.StreamErrorCode(ExpiredGroupErrorCode)}, stream.CancelReadCodes())
			if tt.withManager {
				assert.NotContains(t, mgr.activeGroups, rgs)
			}
		})
	}
}

func TestGroupReader_SetReadDeadline(t *testing.T) {
	stream := &fakeQUICReceiveStream{setReadDeadlineErr: assert.AnError}
	rgs := newGroupReader(123, stream, nil)

	err := rgs.SetReadDeadline(time.Now().Add(time.Hour))

	assert.ErrorIs(t, err, assert.AnError, "the stream's error is passed on")
}

func TestGroupReader_Frames(t *testing.T) {
	t.Run("yields every frame until the group ends", func(t *testing.T) {
		stream := &fakeQUICReceiveStream{reads: []streamResult{{Data: encodedFrames(t, "a", "b")}, {Err: io.EOF}}}
		rgs := newGroupReader(123, stream, nil)

		var got []string
		for frame := range rgs.Frames(nil) {
			got = append(got, string(frame.Body()))
		}

		assert.Equal(t, []string{"a", "b"}, got)
	})

	t.Run("reads no further once the loop breaks", func(t *testing.T) {
		stream := &fakeQUICReceiveStream{reads: []streamResult{{Data: encodedFrames(t, "a", "b")}, {Err: io.EOF}}}
		rgs := newGroupReader(123, stream, nil)

		for range rgs.Frames(nil) {
			break
		}

		next := NewFrame(0)
		require.NoError(t, rgs.ReadFrame(next))
		assert.Equal(t, []byte("b"), next.Body())
	})

	t.Run("yields nothing for an empty group", func(t *testing.T) {
		rgs := newGroupReader(123, &fakeQUICReceiveStream{}, nil)

		for range rgs.Frames(nil) {
			t.Fatal("no frame expected")
		}
	})
}
