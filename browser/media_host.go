package browser

import (
	"math"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/html"

	"github.com/adrianliechti/scout/internal/mp4"
	"github.com/adrianliechti/scout/layout"
)

// A MediaHost plays the media of a page's audio and video elements for a
// window: it decodes the samples the page gives it and presents them, on
// a clock the page sets, the video in the compositor's video layers
// (VideoLayer). The Scout app's host decodes with VideoToolbox and
// AudioToolbox. A page without a host plays its media silently: their
// clocks run and their events fire as they would.
//
// The page calls a host from its goroutines, for each player in order:
// OpenPlayer first, ClosePlayer last. The methods must not block.
type MediaHost interface {
	// OpenPlayer opens a player for a media element's resource.
	OpenPlayer(id int, tracks []MediaTrack)
	// Enqueue gives a player samples of one of its tracks (an index of
	// its tracks), in decode order. Their data is valid during the call.
	Enqueue(id, track int, samples []MediaSample)
	// Flush drops the samples a player was given, before those of a new
	// position (a seek).
	Flush(id int)
	// SetPlayback sets a player's clock and volume.
	SetPlayback(id int, p MediaPlayback)
	// ClosePlayer closes a player.
	ClosePlayer(id int)
}

// MediaTrack is a track of a player's resource.
type MediaTrack struct {
	Kind string // "video" or "audio"
	// Format is the sample entry's type (avc1, hvc1, mp4a...), Codec its
	// RFC 6381 codecs parameter ("avc1.64001f", "mp4a.40.2").
	Format, Codec string
	// ConfigBox names the decoder configuration (avcC, hvcC, av1C, esds,
	// dOps, dfLa) and Config is its payload: for esds, the ES_Descriptor.
	ConfigBox string
	Config    []byte
	// ObjectType is an MPEG-4 audio track's objectTypeIndication (0x40
	// AAC, 0x6B MP3).
	ObjectType byte
	// Timescale is the units in a second of the samples' times.
	Timescale uint32
	// Width and Height are a video's display size, CodedWidth and
	// CodedHeight its pictures'.
	Width, Height, CodedWidth, CodedHeight int
	// SampleRate and Channels are an audio track's.
	SampleRate float64
	Channels   int
}

// MediaSample is a coded sample: a picture, or audio frames.
type MediaSample struct {
	Data []byte
	// DTS and PTS are its decode and presentation times, Duration its
	// duration, in its track's Timescale.
	DTS, PTS int64
	Duration uint32
	// Sync: decoding can start at it (a key frame).
	Sync bool
	// Preroll: it is decoded but not shown or heard; it precedes the
	// position played from.
	Preroll bool
}

// MediaPlayback is a player's clock and volume.
type MediaPlayback struct {
	// Time is the position in the media, in seconds, Rate how fast it
	// advances (0: stopped).
	Time, Rate float64
	Volume     float64 // 0 to 1
	Muted      bool
}

// SetMediaHost sets the host that plays the page's media; nil plays them
// silently. Media loaded already keep playing as they were.
func (p *Page) SetMediaHost(h MediaHost) {
	p.mediaMu.Lock()
	p.mediaHost = h
	p.mediaMu.Unlock()
}

func (p *Page) mediaHostOf() MediaHost {
	p.mediaMu.Lock()
	defer p.mediaMu.Unlock()
	return p.mediaHost
}

var mediaPlayerSeq atomic.Int64

// mediaLookahead is how far ahead of the clock samples are given, and
// mediaPrime how far ahead of a new position before the element has the
// data to play (the rest follows at once).
const (
	mediaLookahead = 3.0
	mediaPrime     = 0.5
)

// mediaFeed gives a host player the samples of a resource, ahead of the
// clock, from its own goroutine.
type mediaFeed struct {
	host   MediaHost
	id     int
	res    *mediaResource
	tracks []*mp4.Track
	video  bool
	done   <-chan struct{} // the page closed

	mu      sync.Mutex
	wake    chan struct{}
	gen     int      // the positions asked for: a start, then seeks
	target  float64  // where the samples start
	waiting []func() // called once those around target are given
	clock   MediaPlayback
	since   time.Time
	ahead   float64 // the samples given reach this far
	closed  bool
}

// newMediaFeed opens a host player for an element's resource: its first
// video track and its first audio track. It returns nil when the resource
// has neither, or the element is in a frame (whose video the compositor
// doesn't show).
func (c *Context) newMediaFeed(m *mediaState, host MediaHost, res *mediaResource, movie *mp4.Movie) *mediaFeed {
	if c.isChildBrowsingContext() {
		return nil
	}
	f := &mediaFeed{host: host, id: int(mediaPlayerSeq.Add(1)), res: res, wake: make(chan struct{}, 1), done: c.page.closed}
	var tracks []MediaTrack
	var hasVideo, hasAudio bool
	for _, t := range movie.Tracks {
		if len(t.Samples) == 0 || t.Kind == mp4.Video && hasVideo || t.Kind == mp4.Audio && hasAudio {
			continue
		}
		hasVideo = hasVideo || t.Kind == mp4.Video
		hasAudio = hasAudio || t.Kind == mp4.Audio
		f.tracks = append(f.tracks, t)
		tracks = append(tracks, MediaTrack{Kind: t.Kind.String(), Format: t.Format, Codec: t.Codec, ConfigBox: t.ConfigBox,
			Config: t.Config, ObjectType: t.ObjectType, Timescale: t.Timescale, Width: t.Width, Height: t.Height,
			CodedWidth: t.CodedWidth, CodedHeight: t.CodedHeight, SampleRate: t.SampleRate, Channels: t.Channels})
	}
	if len(tracks) == 0 {
		return nil
	}
	f.video = hasVideo && isHTMLTag(m.n, "video")
	host.OpenPlayer(f.id, tracks)
	go f.run()
	return f
}

// start starts giving samples from pos; primed is called once those
// around it are given.
func (f *mediaFeed) start(pos float64, primed func()) { f.seek(pos, primed) }

// seek starts again at pos: the host flushes what it was given. primed is
// called once the samples around pos are given (or those of a later
// seek: a seek doesn't wait for one it replaced).
func (f *mediaFeed) seek(pos float64, primed func()) {
	f.mu.Lock()
	f.gen++
	f.target = pos
	f.waiting = append(f.waiting, primed)
	f.mu.Unlock()
	f.signal()
}

// setPlayback sets the host player's clock and volume.
func (f *mediaFeed) setPlayback(p MediaPlayback) {
	f.mu.Lock()
	f.clock, f.since = p, time.Now()
	closed := f.closed
	f.mu.Unlock()
	if !closed {
		f.host.SetPlayback(f.id, p)
	}
	f.signal()
}

// buffered returns how far the samples given reach, in seconds.
func (f *mediaFeed) buffered() float64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ahead
}

// close stops the feed; its goroutine closes the host player. (The
// element closes the resource, which ends a read in progress.)
func (f *mediaFeed) close() {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	f.signal()
}

func (f *mediaFeed) signal() {
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

// now returns the clock's position and the position asked for.
func (f *mediaFeed) state() (gen int, now float64, closed bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now = f.clock.Time + f.clock.Rate*time.Since(f.since).Seconds()
	return f.gen, math.Max(now, f.target), f.closed
}

// run gives the host the samples up to mediaLookahead ahead of the clock,
// and starts again at each seek.
func (f *mediaFeed) run() {
	defer f.host.ClosePlayer(f.id)
	gen := 0
	next := make([]int, len(f.tracks))
	var target float64
	var primed []func() // (those of seeks replaced too)
	for {
		f.mu.Lock()
		if f.closed {
			f.mu.Unlock()
			return
		}
		if f.gen == 0 { // (not started yet)
			f.mu.Unlock()
			select {
			case <-f.wake:
			case <-f.done:
				return
			}
			continue
		}
		if f.gen != gen {
			gen, target = f.gen, f.target
			primed = append(primed, f.waiting...)
			f.waiting, f.ahead = nil, target
			f.mu.Unlock()
			f.host.Flush(f.id)
			for i, t := range f.tracks {
				next[i] = t.DecodeStart(t.Time(target))
				if t.Kind == mp4.Audio && next[i] > 0 {
					next[i]-- // (a frame before, for the decoder's overlap)
				}
			}
		} else {
			f.mu.Unlock()
		}
		_, now, _ := f.state()
		limit := now + mediaLookahead
		if len(primed) > 0 {
			limit = now + mediaPrime
		}
		done, aborted := true, false
		ahead := math.Inf(1)
		for i, t := range f.tracks {
			var batch []MediaSample
			for next[i] < len(t.Samples) && !aborted {
				s := t.Samples[next[i]]
				if t.Seconds(s.DTS) >= limit {
					done = false
					break
				}
				data := make([]byte, s.Size)
				if _, err := f.res.ReadAt(data, s.Offset); err != nil {
					next[i] = len(t.Samples) // (the rest can't be read: the track ends here)
					break
				}
				end := t.Seconds(s.PTS + int64(s.Duration))
				pre := t.Seconds(s.PTS) < target
				if t.Kind == mp4.Audio {
					pre = end <= target
				}
				batch = append(batch, MediaSample{Data: data, DTS: s.DTS, PTS: s.PTS, Duration: s.Duration, Sync: s.Sync, Preroll: pre})
				next[i]++
				if len(batch) == 32 {
					f.host.Enqueue(f.id, i, batch)
					batch = nil
					if g, _, closed := f.state(); g != gen || closed {
						aborted = true
					}
				}
			}
			if len(batch) > 0 && !aborted {
				f.host.Enqueue(f.id, i, batch)
			}
			reach := limit
			if next[i] >= len(t.Samples) {
				reach = math.Inf(1)
			}
			ahead = math.Min(ahead, reach)
		}
		if aborted {
			continue
		}
		f.mu.Lock()
		f.ahead = ahead
		f.mu.Unlock()
		if len(primed) > 0 {
			for _, fn := range primed {
				fn()
			}
			primed = nil
			continue // (the rest of the lookahead)
		}
		var timeout <-chan time.Time
		if !done {
			timeout = time.After(250 * time.Millisecond)
		}
		select {
		case <-f.wake:
		case <-timeout:
		case <-f.done:
			return
		}
	}
}

// ---------------------------------------------------------------------------
// Video layers

// videoPlacement returns where the compositor shows the frames of video
// box b (its content box, which object-fit fills), when a host plays its
// video.
func (c *Context) videoPlacement(b *layout.Box) (VideoPlacement, bool) {
	n := b.Node
	m := c.hstate().media[n]
	if m == nil || m.feed == nil || !m.feed.video {
		return VideoPlacement{}, false
	}
	v := VideoPlacement{Player: m.feed.id, Rect: b.Xform().Rect(b.ContentBox()), Fixed: b.Fixed(),
		Show: c.videoShowsFrames(n)}
	switch b.Style.ObjectFit {
	case layout.ObjectFill:
		v.Fit = "fill"
	case layout.ObjectCover:
		v.Fit = "cover"
	case layout.ObjectNone:
		v.Fit = "none"
	case layout.ObjectScaleDown:
		v.Fit = "scale-down"
	default:
		v.Fit = "contain"
	}
	// the overflow clips of its ancestors, to a fixed one's containing
	// block
	clip, clipped := v.Rect, false
	for p := b.Parent; p != nil; p = p.Parent {
		if p.Fixed() != b.Fixed() {
			break
		}
		if st := p.Style; st != nil && (st.OverflowX != layout.OverflowVisible || st.OverflowY != layout.OverflowVisible) {
			clip = clip.Intersect(p.Xform().Rect(p.PaddingBox()))
			clipped = true
		}
	}
	if clipped {
		v.Clip = clip
	}
	return v, true
}

// videoShowsFrames reports whether a video element that a host plays shows
// its frames rather than its poster: it has data, and has played or seeked
// or has no poster.
func (c *Context) videoShowsFrames(n *html.Node) bool {
	m := c.hstate().media[n]
	if m == nil || m.feed == nil || !m.feed.video || m.readyState < haveCurrentData {
		return false
	}
	return !m.showPoster || attr(n, "poster") == ""
}
