package moqt

import (
	"testing"
	"time"

	"github.com/qumo-dev/gomoqt/moqt/internal/message"
	"github.com/qumo-dev/gomoqt/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGroupWriter_GroupSequence(t *testing.T) {
	sgs := newGroupWriter(&fakeQUICSendStream{}, GroupSequence(789), newGroupWriterManager())

	assert.Equal(t, GroupSequence(789), sgs.GroupSequence())
}

func TestGroupWriter_WriteFrame(t *testing.T) {
	payload := func() *Frame {
		frame := NewFrame(10)
		_, _ = frame.Write([]byte("test data"))
		return frame
	}
	tests := map[string]struct {
		frame       *Frame
		writes      []streamResult
		wantErr     error
		wantWritten []byte
	}{
		"a frame": {
			frame: payload(),
			// timestamp delta 0, length 9, then the payload
			wantWritten: append([]byte{0, 9}, "test data"...),
		},
		"a nil frame writes nothing": {
			frame: nil,
		},
		"a failed write is returned": {
			frame:   payload(),
			writes:  []streamResult{{Err: assert.AnError}},
			wantErr: assert.AnError,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			stream := &fakeQUICSendStream{writes: tt.writes}
			sgs := newGroupWriter(stream, GroupSequence(123), newGroupWriterManager())

			err := sgs.WriteFrame(tt.frame)

			assert.ErrorIs(t, err, tt.wantErr)
			assert.Equal(t, string(tt.wantWritten), string(stream.Written()))
		})
	}
}

func TestGroupWriter_SetWriteDeadline(t *testing.T) {
	stream := &fakeQUICSendStream{setWriteDeadlineErr: assert.AnError}
	sgs := newGroupWriter(stream, GroupSequence(1), newGroupWriterManager())

	err := sgs.SetWriteDeadline(time.Now().Add(time.Minute))

	assert.ErrorIs(t, err, assert.AnError, "the stream's error is passed on")
}

func TestGroupWriter_Close(t *testing.T) {
	manager := newGroupWriterManager()
	sgs := newGroupWriter(&fakeQUICSendStream{}, GroupSequence(1), manager)
	require.Equal(t, 1, manager.countGroups())

	err := sgs.Close()

	assert.NoError(t, err)
	assert.Equal(t, 0, manager.countGroups(), "the closed group is released")
}

// A stream whose Close fails has ended all the same: the group is released,
// or Max Age tracking would hold it as open.
func TestGroupWriter_Close_StreamCloseFails(t *testing.T) {
	manager := newGroupWriterManager()
	sgs := newGroupWriter(&fakeQUICSendStream{closeErr: assert.AnError}, GroupSequence(1), manager)

	_ = sgs.Close()

	assert.Equal(t, 0, manager.countGroups())
}

// Closing a group already cancelled reports the cancellation as a GroupError.
func TestGroupWriter_Close_AfterCancelWrite(t *testing.T) {
	sgs := newGroupWriter(&fakeQUICSendStream{}, GroupSequence(1), newGroupWriterManager())
	sgs.CancelWrite(ExpiredGroupErrorCode)

	err := sgs.Close()

	var groupErr *GroupError
	require.ErrorAs(t, err, &groupErr)
	assert.Equal(t, ExpiredGroupErrorCode, groupErr.GroupErrorCode())
}

func TestGroupWriter_Context(t *testing.T) {
	sgs := newGroupWriter(&fakeQUICSendStream{}, GroupSequence(123), newGroupWriterManager())

	assert.Equal(t, message.StreamTypeGroup, sgs.Context().Value(uniStreamTypeCtxKey))
}

func TestGroupWriter_CancelWrite(t *testing.T) {
	tests := map[string]struct {
		hasManager bool
	}{
		"with group manager":    {hasManager: true},
		"without group manager": {hasManager: false},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			stream := &fakeQUICSendStream{}
			var manager *groupWriterManager
			if tt.hasManager {
				manager = newGroupWriterManager()
			}
			sgs := newGroupWriter(stream, GroupSequence(1), manager)

			sgs.CancelWrite(GroupErrorCode(123))

			assert.Equal(t, []transport.StreamErrorCode{123}, stream.CancelWriteCodes())
			if tt.hasManager {
				assert.Equal(t, 0, manager.countGroups())
			}
		})
	}
}
