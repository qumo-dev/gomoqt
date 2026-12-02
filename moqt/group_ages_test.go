package moqt

import (
	"bytes"
	"math"
	"testing"
	"time"

	"github.com/qumo-dev/gomoqt/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// agedGroup opens a group of seq tracked by ages, on a fake stream.
func agedGroup(tb testing.TB, ages *groupAges, seq GroupSequence) (*GroupWriter, *fakeQUICSendStream) {
	tb.Helper()
	stream := &fakeQUICSendStream{}
	gw := newGroupWriter(stream, seq, nil)
	gw.ages = ages
	ages.add(gw)
	return gw, stream
}

// writeAt writes an empty frame at timestamp ms, in milliseconds.
func writeAt(tb testing.TB, gw *GroupWriter, ms int) {
	tb.Helper()
	f := NewFrame(0)
	f.Timestamp = time.Duration(ms) * time.Millisecond
	require.NoError(tb, gw.WriteFrame(f))
}

func TestGroupAges_Expiry(t *testing.T) {
	// In milliseconds. Group 1 starts at 0, and
	// group 2's first frame at 100 is group 1's reach.
	tests := map[string]struct {
		maxAge      time.Duration
		g2Frames    []int
		wantExpired bool
	}{
		"age below max age":              {maxAge: 500, g2Frames: []int{100, 599}},
		"age equal to max age expires":   {maxAge: 500, g2Frames: []int{100, 600}, wantExpired: true},
		"age above max age expires":      {maxAge: 500, g2Frames: []int{100, 900}, wantExpired: true},
		"zero max age keeps only latest": {maxAge: 0, g2Frames: []int{100}, wantExpired: true},
		"timestamps going backwards":     {maxAge: 500, g2Frames: []int{100, 50}},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			config := &SubscribeConfig{MaxAge: tt.maxAge * time.Millisecond}
			ages := &groupAges{config: func() *SubscribeConfig { return config }}

			g1, s1 := agedGroup(t, ages, 1)
			writeAt(t, g1, 0)
			writeAt(t, g1, 450) // its own later frames do not bound it

			g2, s2 := agedGroup(t, ages, 2)
			for _, ts := range tt.g2Frames {
				writeAt(t, g2, ts)
			}

			if tt.wantExpired {
				assert.Equal(t, []transport.StreamErrorCode{streamDeliveryTimeout}, s1.CancelWriteCodes())
			} else {
				assert.Empty(t, s1.CancelWriteCodes())
			}
			assert.Empty(t, s2.CancelWriteCodes(), "the latest group never expires")
		})
	}
}

// A frame refused for its timestamp leaves the other groups' expiry as it was.
func TestGroupAges_RefusedTimestampIsNotObserved(t *testing.T) {
	config := &SubscribeConfig{MaxAge: time.Second}
	ages := &groupAges{config: func() *SubscribeConfig { return config }}
	g1, s1 := agedGroup(t, ages, 1)
	writeAt(t, g1, 0)
	g2, _ := agedGroup(t, ages, 2)
	f := NewFrame(0)
	f.Timestamp = -time.Hour

	err := g2.WriteFrame(f)
	writeAt(t, g2, 500)

	assert.ErrorIs(t, err, ErrTimestampOutOfRange)
	assert.Empty(t, s1.CancelWriteCodes(), "group 2 starts at 500 ms, half a second past group 1")
}

func TestGroupAges_SuccessorWithoutFrameNeverExpires(t *testing.T) {
	config := &SubscribeConfig{MaxAge: 0}
	ages := &groupAges{config: func() *SubscribeConfig { return config }}

	g1, s1 := agedGroup(t, ages, 1)
	writeAt(t, g1, 0)
	_, _ = agedGroup(t, ages, 2) // opened, but has presented no frame
	writeAt(t, g1, 10_000)

	assert.Empty(t, s1.CancelWriteCodes(), "nothing proves where group 1 stops")
}

func TestGroupAges_ReachIsTheNextGroupBySequence(t *testing.T) {
	// Groups 1 and 3 are open; group 2 already closed. Group 1's reach is
	// group 2's first frame, not group 3's.
	config := &SubscribeConfig{MaxAge: time.Second}
	ages := &groupAges{config: func() *SubscribeConfig { return config }}

	g1, s1 := agedGroup(t, ages, 1)
	writeAt(t, g1, 0)
	g2, _ := agedGroup(t, ages, 2)
	writeAt(t, g2, 200)
	require.NoError(t, g2.Close())
	g3, s3 := agedGroup(t, ages, 3)
	writeAt(t, g3, 1100) // age of group 1 = 1100-200 = 900 < 1000
	assert.Empty(t, s1.CancelWriteCodes())

	writeAt(t, g3, 1200) // age of group 1 = 1000: expired
	assert.Equal(t, []transport.StreamErrorCode{streamDeliveryTimeout}, s1.CancelWriteCodes())
	assert.Empty(t, s3.CancelWriteCodes(), "the latest group never expires")
}

func TestGroupAges_HugeMaxAgeDoesNotOverflow(t *testing.T) {
	config := &SubscribeConfig{MaxAge: math.MaxInt64}
	ages := &groupAges{config: func() *SubscribeConfig { return config }}

	g1, s1 := agedGroup(t, ages, 1)
	writeAt(t, g1, 0)
	g2, _ := agedGroup(t, ages, 2)
	writeAt(t, g2, 1)
	writeAt(t, g2, 1<<43)

	assert.Empty(t, s1.CancelWriteCodes())
}

func TestGroupAges_PrunesClosedGroups(t *testing.T) {
	config := &SubscribeConfig{}
	ages := &groupAges{config: func() *SubscribeConfig { return config }}

	for seq := GroupSequence(1); seq <= 100; seq++ {
		gw, _ := agedGroup(t, ages, seq)
		writeAt(t, gw, int(seq))
		require.NoError(t, gw.Close())
	}

	ages.mu.Lock()
	defer ages.mu.Unlock()
	assert.Empty(t, ages.groups, "no open group needs a reach")
}

func TestGroupAges_PrunesClosedGroupsBehindAnOpenOne(t *testing.T) {
	config := &SubscribeConfig{MaxAge: time.Hour}
	ages := &groupAges{config: func() *SubscribeConfig { return config }}
	held, _ := agedGroup(t, ages, 1)
	writeAt(t, held, 1)

	for seq := GroupSequence(2); seq <= 100; seq++ {
		gw, _ := agedGroup(t, ages, seq)
		writeAt(t, gw, int(seq))
		require.NoError(t, gw.Close())
	}

	ages.mu.Lock()
	defer ages.mu.Unlock()
	assert.Len(t, ages.groups, 2, "the open group and its successor, its reach")
}

func TestGroupAges_SuccessorWithoutFrameKeepsGroup(t *testing.T) {
	config := &SubscribeConfig{}
	ages := &groupAges{config: func() *SubscribeConfig { return config }}
	g1, s1 := agedGroup(t, ages, 1)
	writeAt(t, g1, 0)
	agedGroup(t, ages, 2) // open, no frame yet
	g3, _ := agedGroup(t, ages, 3)

	writeAt(t, g3, 5000)

	assert.Empty(t, s1.CancelWriteCodes(), "group 1's successor has presented nothing")
}

func TestGroupWriter_FrameRange(t *testing.T) {
	tests := map[string]struct {
		frameStart, frameEnd uint64
		wantTimestamps       []int
	}{
		"whole group":        {wantTimestamps: []int{10, 20, 30, 40}},
		"from frame 2":       {frameStart: 2, wantTimestamps: []int{30, 40}},
		"before frame 2":     {frameEnd: 2, wantTimestamps: []int{10, 20}},
		"frames 1 and 2":     {frameStart: 1, frameEnd: 3, wantTimestamps: []int{20, 30}},
		"start past the end": {frameStart: 9, wantTimestamps: nil},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			stream := &fakeQUICSendStream{}
			gw := newGroupWriter(stream, 1, nil)
			gw.frameStart, gw.frameEnd = tt.frameStart, tt.frameEnd

			for _, ts := range []int{10, 20, 30, 40} {
				writeAt(t, gw, ts)
			}

			// The first frame sent is delta-encoded from 0, so the stream
			// decodes on its own.
			r := bytes.NewReader(stream.Written())
			var got []int
			var codec frameCodec
			for r.Len() > 0 {
				f := NewFrame(0)
				require.NoError(t, codec.decode(r, f))
				got = append(got, int(f.Timestamp.Milliseconds()))
			}
			assert.Equal(t, tt.wantTimestamps, got)
		})
	}
}
