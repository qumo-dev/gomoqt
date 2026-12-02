package moqt

import "sync"

// fakePathInfoProvider is a TrackHandler and TrackInfoProvider for many
// broadcasts: it reports the info stored for each path, records the paths it
// was asked about, and whether it served a track.
type fakePathInfoProvider struct {
	mu     sync.Mutex
	info   map[BroadcastPath]PublishInfo
	asked  []BroadcastPath
	served bool
}

var _ TrackInfoProvider = (*fakePathInfoProvider)(nil)

func (p *fakePathInfoProvider) ServeTrack(*TrackWriter) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.served = true
}

func (p *fakePathInfoProvider) TrackInfo(path BroadcastPath, _ TrackName) (PublishInfo, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asked = append(p.asked, path)
	info, ok := p.info[path]
	return info, ok
}

func (p *fakePathInfoProvider) wasServed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.served
}
