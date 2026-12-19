package browser

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adrianliechti/scout/internal/mp4"
)

// mediaServer serves the MP4 test files with range requests (http.ServeContent)
// under /, without them under /noranges/, and a 404 and a WebM header.
type mediaServer struct {
	*httptest.Server
	ranges atomic.Int32 // range requests served
	hits   atomic.Int32 // requests
}

func newMediaServer(t *testing.T) *mediaServer {
	t.Helper()
	ms := &mediaServer{}
	ms.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ms.hits.Add(1)
		name := r.URL.Path[strings.LastIndexByte(r.URL.Path, '/')+1:]
		switch name {
		case "clip.webm":
			w.Header().Set("Content-Type", "video/webm")
			w.Write([]byte("\x1a\x45\xdf\xa3\x9f\x42\x86\x81\x01webm-but-not-really"))
			return
		case "missing.mp4":
			http.NotFound(w, r)
			return
		}
		data, err := os.ReadFile("../internal/mp4/testdata/" + name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		if strings.HasPrefix(r.URL.Path, "/noranges/") {
			w.Write(data)
			return
		}
		if r.Header.Get("Range") != "" {
			ms.ranges.Add(1)
		}
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
	}))
	t.Cleanup(ms.Close)
	return ms
}

func newMediaPage(t *testing.T) *Page {
	t.Helper()
	b := New(Options{LoadMedia: true})
	t.Cleanup(b.Close)
	return b.NewPage()
}

// waitFor evaluates expr until it is want.
func waitFor(t *testing.T, p *Page, expr, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var got string
	for time.Now().Before(deadline) {
		if got = eval(t, p, expr); got == want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s = %q, want %q", expr, got, want)
}

// mediaLog is a script that records the events of the media elements.
const mediaLog = `<script>
window.log = [];
for (const t of ['loadstart','durationchange','resize','loadedmetadata','loadeddata','canplay','canplaythrough','play','playing','pause','ended','seeking','seeked','emptied','abort','error','suspend','waiting'])
  document.addEventListener(t, e => log.push((e.target.id || e.target.localName) + ':' + t), true);
</script>`

func TestMediaMetadata(t *testing.T) {
	ms := newMediaServer(t)
	for _, file := range []string{"av.mp4", "faststart.mp4", "noranges/av.mp4"} {
		t.Run(file, func(t *testing.T) {
			p := newMediaPage(t)
			loadHTML(t, p, mediaLog+`<video id=v src="`+ms.URL+`/`+file+`"></video>`)
			waitFor(t, p, `log.includes('v:canplaythrough')`, "true")
			for expr, want := range map[string]string{
				`log.join()`: "v:loadstart,v:durationchange,v:resize,v:loadedmetadata,v:loadeddata,v:canplay,v:canplaythrough",
				`[v.duration, v.videoWidth, v.videoHeight, v.readyState, v.networkState, v.paused, v.ended].join()`: "1,64,48,4,1,true,false",
				`v.currentSrc == '` + ms.URL + `/` + file + `'`:                                                     "true",
				`[v.seekable.length, v.seekable.end(0), v.buffered.end(0), v.error].join()`:                         "1,1,1,",
				// the video's natural size
				`[v.offsetWidth, v.offsetHeight].join()`: "64,48",
			} {
				if got := eval(t, p, expr); got != want {
					t.Errorf("%s = %q, want %q", expr, got, want)
				}
			}
		})
	}
}

// Media resources are read in ranges: the first, then chunks as needed.
func TestMediaRanges(t *testing.T) {
	defer func(f, c int64) { mediaFirst, mediaChunk = f, c }(mediaFirst, mediaChunk)
	mediaFirst, mediaChunk = 512, 1024 // (av.mp4 has its movie box at the end)
	ms := newMediaServer(t)
	p := newMediaPage(t)
	loadHTML(t, p, mediaLog+`<video id=v src="`+ms.URL+`/av.mp4"></video>`)
	waitFor(t, p, `log.includes('v:canplaythrough')`, "true")
	if got := eval(t, p, `[v.duration, v.videoWidth].join()`); got != "1,64" {
		t.Errorf("duration, width: %s", got)
	}
	if n := ms.ranges.Load(); n < 2 {
		t.Errorf("%d range requests", n)
	}
}

func TestMediaPlayToEnd(t *testing.T) {
	ms := newMediaServer(t)
	p := newMediaPage(t)
	loadHTML(t, p, mediaLog+`<script>
window.a = new Audio('`+ms.URL+`/audio.m4a'); a.id = 'a';
for (const t of ['play','playing','pause','ended','seeking','seeked']) a.addEventListener(t, e => log.push('a:' + t));
a.addEventListener('timeupdate', () => window.updates = (window.updates || 0) + 1);
window.played = 'pending';
a.play().then(() => played = 'resolved', e => played = e.name);
</script>`)
	waitFor(t, p, `played`, "resolved")
	if got := eval(t, p, `[a.paused, a.duration].join()`); got != "false,0.5" {
		t.Errorf("playing: %s", got)
	}
	waitFor(t, p, `log.includes('a:ended')`, "true")
	if got := eval(t, p, `[a.paused, a.ended, a.currentTime, updates > 1].join()`); got != "true,true,0.5,true" {
		t.Errorf("ended: %s", got)
	}
	if got := eval(t, p, `log.filter(e => e.startsWith('a:')).join()`); got != "a:play,a:playing,a:pause,a:ended" {
		t.Errorf("events: %s", got)
	}
	// playing an ended element starts over
	eval(t, p, `log = []; a.play(); 0`)
	waitFor(t, p, `log.includes('a:seeked')`, "true")
	if got := eval(t, p, `[a.paused, a.ended, a.currentTime < 0.4].join()`); got != "false,false,true" {
		t.Errorf("again: %s", got)
	}
	// pause rejects a pending play() and stops the clock
	eval(t, p, `a.pause(); window.t0 = a.currentTime; 0`)
	time.Sleep(100 * time.Millisecond)
	if got := eval(t, p, `a.currentTime == t0 && a.paused`); got != "true" {
		t.Errorf("paused clock moved: %s", got)
	}
}

func TestMediaLoop(t *testing.T) {
	ms := newMediaServer(t)
	p := newMediaPage(t)
	loadHTML(t, p, mediaLog+`<audio id=a loop src="`+ms.URL+`/audio.m4a"></audio><script>a.play()</script>`)
	waitFor(t, p, `log.filter(e => e == 'a:seeked').length >= 2`, "true")
	if got := eval(t, p, `[a.paused, a.ended, log.includes('a:ended')].join()`); got != "false,false,false" {
		t.Errorf("looping: %s", got)
	}
}

func TestMediaSeek(t *testing.T) {
	ms := newMediaServer(t)
	p := newMediaPage(t)
	loadHTML(t, p, mediaLog+`<video id=v src="`+ms.URL+`/av.mp4"></video>`)
	waitFor(t, p, `v.readyState`, "4")
	if got := eval(t, p, `log = []; v.currentTime = 0.6; [v.seeking, v.currentTime].join()`); got != "true,0.6" {
		t.Errorf("seeking: %s", got)
	}
	waitFor(t, p, `v.seeking`, "false")
	if got := eval(t, p, `[log.join(), v.currentTime].join()`); got != "v:seeking,v:seeked,0.6" {
		t.Errorf("seeked: %s", got)
	}
	// past the end: the end
	eval(t, p, `v.currentTime = 5; 0`)
	waitFor(t, p, `v.seeking`, "false")
	if got := eval(t, p, `[v.currentTime, v.ended].join()`); got != "1,true" {
		t.Errorf("seek past the end: %s", got)
	}
	// before the metadata: the default playback start position
	eval(t, p, `window.w = document.createElement('video'); w.currentTime = 0.25; w.src = '`+ms.URL+`/av.mp4'; 0`)
	waitFor(t, p, `w.readyState`, "4")
	if got := eval(t, p, `w.currentTime`); got != "0.25" {
		t.Errorf("start position: %s", got)
	}
}

// Resource selection tries the <source> elements in turn: one of a type
// that can't play, one that fails to load, one in a format scout doesn't
// read, then one it does.
func TestMediaSourceFallback(t *testing.T) {
	ms := newMediaServer(t)
	p := newMediaPage(t)
	loadHTML(t, p, mediaLog+`<video id=v>
<source id=s1 src="`+ms.URL+`/clip.ogv" type="video/x-unknown">
<source id=s2 src="`+ms.URL+`/missing.mp4" type="video/mp4">
<source id=s3 src="`+ms.URL+`/clip.webm" type="video/webm">
<source id=s4 src="`+ms.URL+`/faststart.mp4" type="video/mp4">
</video>`)
	waitFor(t, p, `log.includes('v:canplaythrough')`, "true")
	if got := eval(t, p, `log.filter(e => e.endsWith(':error')).join()`); got != "s1:error,s2:error,s3:error" {
		t.Errorf("errors: %s", got)
	}
	if got := eval(t, p, `[v.currentSrc.endsWith('/faststart.mp4'), v.duration, v.error].join()`); got != "true,1," {
		t.Errorf("selected: %s", got)
	}
}

// A resource in a format scout doesn't read plays on the clock alone, for
// an unknown duration; so do media without LoadMedia.
func TestMediaUnreadFormat(t *testing.T) {
	ms := newMediaServer(t)
	p := newMediaPage(t)
	loadHTML(t, p, mediaLog+`<video id=v src="`+ms.URL+`/clip.webm"></video><script>
window.played = 'pending'; v.play().then(() => played = 'resolved', e => played = e.name);
</script>`)
	waitFor(t, p, `played`, "resolved")
	if got := eval(t, p, `[v.duration, v.readyState, v.paused, v.error, log.includes('v:loadedmetadata')].join()`); got != "NaN,4,false,,true" {
		t.Errorf("unread format: %s", got)
	}

	_, q := newTestPage(t) // (no LoadMedia)
	before := ms.hits.Load()
	loadHTML(t, q, mediaLog+`<video id=v src="`+ms.URL+`/av.mp4"></video>`)
	waitFor(t, q, `log.includes('v:canplaythrough')`, "true")
	if got := eval(t, q, `[v.duration, v.videoWidth, v.readyState].join()`); got != "NaN,0,4" {
		t.Errorf("without LoadMedia: %s", got)
	}
	if n := ms.hits.Load() - before; n != 0 {
		t.Errorf("without LoadMedia: %d requests", n)
	}
}

func TestMediaNotFound(t *testing.T) {
	ms := newMediaServer(t)
	p := newMediaPage(t)
	loadHTML(t, p, mediaLog+`<video id=v src="`+ms.URL+`/missing.mp4"></video>`)
	waitFor(t, p, `log.includes('v:error')`, "true")
	if got := eval(t, p, `[v.error.code, v.error.message, v.networkState, v.readyState].join()`); got != "4,MEDIA_ELEMENT_ERROR: Format error,3,0" {
		t.Errorf("error: %s", got)
	}
	eval(t, p, `window.played = 'pending'; v.play().then(() => played = 'resolved', e => played = e.name); 0`)
	waitFor(t, p, `played`, "NotSupportedError")
}

func TestMediaPreloadNone(t *testing.T) {
	ms := newMediaServer(t)
	p := newMediaPage(t)
	before := ms.hits.Load()
	loadHTML(t, p, mediaLog+`<video id=v preload=none src="`+ms.URL+`/faststart.mp4"></video>`)
	waitFor(t, p, `log.join()`, "v:loadstart,v:suspend")
	if n := ms.hits.Load() - before; n != 0 {
		t.Errorf("preload=none fetched %d times", n)
	}
	if got := eval(t, p, `[v.networkState, v.readyState].join()`); got != "1,0" {
		t.Errorf("suspended: %s", got)
	}
	eval(t, p, `v.play(); 0`)
	waitFor(t, p, `log.includes('v:playing')`, "true")
	if got := eval(t, p, `v.duration`); got != "1" {
		t.Errorf("duration after play: %s", got)
	}
}

func TestMediaLoadAndRemove(t *testing.T) {
	ms := newMediaServer(t)
	p := newMediaPage(t)
	loadHTML(t, p, mediaLog+`<video id=v autoplay muted src="`+ms.URL+`/av.mp4"></video>`)
	waitFor(t, p, `log.includes('v:playing')`, "true")
	// removed from the document: it pauses
	eval(t, p, `window.vid = v; log = []; vid.remove(); 0`)
	waitFor(t, p, `vid.paused`, "true")
	if got := eval(t, p, `log.join()`); got != "" { // (detached: the events don't reach the document)
		t.Errorf("removed: %s", got)
	}
	// a new src: the load algorithm starts over
	eval(t, p, `document.body.append(vid); log = []; v.src = '`+ms.URL+`/hevc.mp4'; 0`)
	waitFor(t, p, `log.includes('v:canplaythrough')`, "true")
	if got := eval(t, p, `[log.slice(0, 3).join(' '), v.duration, v.paused].join()`); got != "v:abort v:emptied v:loadstart,0.5,false" { // (autoplay again)
		t.Errorf("new src: %s", got)
	}
}

// A click on a media element with controls plays or pauses it.
func TestMediaControlsClick(t *testing.T) {
	ms := newMediaServer(t)
	p := newMediaPage(t)
	loadHTML(t, p, mediaLog+`<video id=v controls src="`+ms.URL+`/av.mp4"></video>`)
	waitFor(t, p, `v.readyState`, "4")
	eval(t, p, `v.click(); 0`)
	waitFor(t, p, `v.paused`, "false")
	eval(t, p, `v.click(); 0`)
	waitFor(t, p, `v.paused`, "true")
}

// fakeHost records what a page asks of its MediaHost.
type fakeHost struct {
	gate     chan struct{} // Enqueue waits until it is closed (nil: never)
	mu       sync.Mutex
	opened   map[int][]MediaTrack
	samples  map[int][][]MediaSample // by player, by track
	flushes  map[int]int
	playback map[int][]MediaPlayback
	closed   map[int]bool
}

func newFakeHost() *fakeHost {
	return &fakeHost{opened: map[int][]MediaTrack{}, samples: map[int][][]MediaSample{}, flushes: map[int]int{},
		playback: map[int][]MediaPlayback{}, closed: map[int]bool{}}
}

func (h *fakeHost) OpenPlayer(id int, tracks []MediaTrack) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.opened[id] = tracks
	h.samples[id] = make([][]MediaSample, len(tracks))
}

func (h *fakeHost) Enqueue(id, track int, samples []MediaSample) {
	if h.gate != nil {
		<-h.gate
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed[id] || h.opened[id] == nil {
		panic(fmt.Sprintf("samples for player %d, not open", id))
	}
	for _, s := range samples {
		s.Data = bytes.Clone(s.Data)
		h.samples[id][track] = append(h.samples[id][track], s)
	}
}

func (h *fakeHost) Flush(id int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.flushes[id]++
	for i := range h.samples[id] {
		h.samples[id][i] = nil
	}
}

func (h *fakeHost) SetPlayback(id int, p MediaPlayback) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.playback[id] = append(h.playback[id], p)
}

func (h *fakeHost) ClosePlayer(id int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed[id] = true
}

func (h *fakeHost) player() (int, []MediaTrack, [][]MediaSample, []MediaPlayback, int, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, tr := range h.opened {
		return id, tr, h.samples[id], append([]MediaPlayback(nil), h.playback[id]...), h.flushes[id], h.closed[id]
	}
	return 0, nil, nil, nil, 0, false
}

func TestMediaHost(t *testing.T) {
	ms := newMediaServer(t)
	_, p := newTestPage(t) // (a host loads media without LoadMedia)
	host := newFakeHost()
	p.SetMediaHost(host)
	loadHTML(t, p, mediaLog+`<video id=v src="`+ms.URL+`/av.mp4"></video>`)
	waitFor(t, p, `v.readyState`, "4")
	// (the rest of the lookahead follows the start)
	deadline := time.Now().Add(5 * time.Second)
	id, tracks, samples, _, _, _ := host.player()
	for len(samples) == 2 && (len(samples[0]) < 25 || len(samples[1]) < 23) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		id, tracks, samples, _, _, _ = host.player()
	}
	if len(tracks) != 2 || tracks[0].Kind != "video" || tracks[0].Codec != "avc1.4d400a" || tracks[0].ConfigBox != "avcC" ||
		tracks[1].Kind != "audio" || tracks[1].Codec != "mp4a.40.2" || tracks[1].SampleRate != 22050 || tracks[0].Width != 64 {
		t.Fatalf("player %d tracks: %+v", id, tracks)
	}
	// the whole second is within the lookahead: every sample was given,
	// with its data, in decode order
	data, _ := os.ReadFile("../internal/mp4/testdata/av.mp4")
	movie, err := mp4.Open(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	for k, tr := range movie.Tracks {
		got := samples[k]
		if len(got) != len(tr.Samples) {
			t.Fatalf("track %d: %d samples given, want %d", k, len(got), len(tr.Samples))
		}
		for i, s := range tr.Samples {
			g := got[i]
			if g.DTS != s.DTS || g.PTS != s.PTS || g.Sync != s.Sync || !bytes.Equal(g.Data, data[s.Offset:s.Offset+int64(s.Size)]) {
				t.Fatalf("track %d sample %d: %+v", k, i, g)
			}
		}
	}
	if !samples[1][0].Preroll || samples[1][1].Preroll || samples[0][0].Preroll {
		t.Errorf("preroll: audio %v %v, video %v", samples[1][0].Preroll, samples[1][1].Preroll, samples[0][0].Preroll)
	}

	// play: the host's clock runs; pause: it stops
	eval(t, p, `v.play(); 0`)
	waitFor(t, p, `log.includes('v:playing')`, "true")
	_, _, _, pb, _, _ := host.player()
	if last := pb[len(pb)-1]; last.Rate != 1 || last.Volume != 1 || last.Muted {
		t.Errorf("playing: %+v", last)
	}
	eval(t, p, `v.pause(); v.muted = true; 0`)
	_, _, _, pb, _, _ = host.player()
	if last := pb[len(pb)-1]; last.Rate != 0 || !last.Muted || last.Time <= 0 {
		t.Errorf("paused: %+v", last)
	}

	// a seek flushes, and gives the samples from the key frame before
	_, _, _, _, flushes, _ := host.player()
	eval(t, p, `v.currentTime = 0.5; 0`)
	waitFor(t, p, `v.seeking`, "false")
	_, _, samples, pb, f2, _ := host.player()
	if f2 != flushes+1 {
		t.Errorf("flushes: %d, then %d", flushes, f2)
	}
	if s := samples[0][0]; s.PTS != 5120 || !s.Sync || !s.Preroll || samples[0][1].PTS != 7168 && samples[0][1].Preroll {
		t.Errorf("after the seek, video starts with %+v", s)
	}
	if last := pb[len(pb)-1]; last.Time != 0.5 || last.Rate != 0 {
		t.Errorf("seeked: %+v", last)
	}

	// another document: the player closes
	loadHTML(t, p, `<p>next</p>`)
	deadline = time.Now().Add(5 * time.Second)
	for {
		if _, _, _, _, _, closed := host.player(); closed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the player wasn't closed")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// The compositor puts a video the host plays in a layer of its own, in
// paint order: what is painted after it is in a document layer above.
func TestMediaVideoLayer(t *testing.T) {
	ms := newMediaServer(t)
	_, p := newTestPage(t)
	p.SetMediaHost(newFakeHost())
	loadHTML(t, p, `<body style="margin:0"><div style="height:100px"></div>
<video id=v src="`+ms.URL+`/av.mp4" poster="data:image/gif;base64,R0lGODlhAQABAIAAAP///wAAACH5BAEAAAAALAAAAAABAAEAAAICRAEAOw==" style="display:block;width:320px;height:240px;object-fit:cover"></video>
<p style="position:relative;margin-top:-20px">over the video</p></body>`)
	waitFor(t, p, `v.readyState`, "4")
	comp := p.NewCompositor(nil)
	layers := func() []CompositorLayer {
		t.Helper()
		f, err := comp.Frame(CompositeOptions{Scale: 1})
		if err != nil {
			t.Fatal(err)
		}
		if f.LayersChanged {
			return f.Layers
		}
		return nil
	}
	ls := layers()
	var kinds []LayerKind
	var video CompositorLayer
	for _, l := range ls {
		kinds = append(kinds, l.Kind)
		if l.Kind == VideoLayer {
			video = l
		}
	}
	if fmt.Sprint(kinds) != fmt.Sprint([]LayerKind{DocumentLayer, VideoLayer, DocumentLayer}) {
		t.Fatalf("layers: %v", kinds)
	}
	v := video.Video
	if v.Player == 0 || v.Rect.X != 0 || v.Rect.Y != 100 || v.Rect.W != 320 || v.Rect.H != 240 || v.Fit != "cover" || v.Fixed || v.Show {
		t.Errorf("video layer: %+v", v)
	}
	// once it plays, it shows its frames rather than its poster
	eval(t, p, `v.play(); 0`)
	waitFor(t, p, `v.paused`, "false")
	var shown bool
	for range 3 {
		for _, l := range layers() {
			if l.Kind == VideoLayer {
				shown = l.Video.Show
			}
		}
	}
	if !shown {
		t.Errorf("the playing video doesn't show its frames")
	}
}

// A seek before the samples of the start are given: the element still
// gets ready, and the seek completes.
func TestMediaSeekWhilePriming(t *testing.T) {
	ms := newMediaServer(t)
	_, p := newTestPage(t)
	host := newFakeHost()
	host.gate = make(chan struct{})
	p.SetMediaHost(host)
	loadHTML(t, p, mediaLog) // (a video without data delays the load event)
	eval(t, p, `window.v = document.createElement('video'); v.id = 'v';
v.addEventListener('loadedmetadata', () => v.currentTime = 0.5);
v.src = '`+ms.URL+`/av.mp4'; document.body.append(v); 0`)
	waitFor(t, p, `log.includes('v:seeking')`, "true")
	if got := eval(t, p, `[v.readyState, v.seeking].join()`); got != "1,true" {
		t.Errorf("priming: %s", got)
	}
	close(host.gate)
	waitFor(t, p, `log.includes('v:canplaythrough') && log.includes('v:seeked')`, "true")
	if got := eval(t, p, `[v.readyState, v.seeking, v.currentTime].join()`); got != "4,false,0.5" {
		t.Errorf("primed: %s", got)
	}
}
