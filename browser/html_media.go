package browser

// HTMLMediaElement (<audio>, <video>): no media is decoded. Playback is
// simulated: play() starts at once and the element reports itself ready.

import (
	"math"
	"strings"

	"golang.org/x/net/html"

	"github.com/adrianliechti/scout/js"
)

type mediaState struct {
	paused        bool
	readyState    int
	networkState  int
	currentTime   float64
	volume        float64
	muted         bool
	rate, defRate float64
	preservePitch bool
	sinkID        string // the audio output device (setSinkId)
}

func (c *Context) media(n *html.Node) *mediaState {
	hs := c.hstate()
	if hs.media == nil {
		hs.media = map[*html.Node]*mediaState{}
	}
	m := hs.media[n]
	if m == nil {
		m = &mediaState{paused: true, volume: 1, rate: 1, defRate: 1, muted: hasAttr(n, "muted"), preservePitch: true}
		hs.media[n] = m
	}
	return m
}

// canPlayType answers HTMLMediaElement.canPlayType for the containers and
// codecs a typical desktop browser plays.
func canPlayType(t string) string {
	parts := strings.Split(t, ";")
	mime := strings.ToLower(strings.TrimSpace(parts[0]))
	var codecs []string
	hasCodecs := false
	for _, p := range parts[1:] {
		k, v, ok := strings.Cut(strings.TrimSpace(p), "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(k), "codecs") {
			continue
		}
		hasCodecs = true
		v = strings.Trim(strings.TrimSpace(v), `"`)
		for _, cd := range strings.Split(v, ",") {
			if cd = strings.TrimSpace(cd); cd != "" {
				codecs = append(codecs, cd)
			}
		}
	}
	// Single-codec types: "probably" alone, and they take no codecs list
	// (an empty one is tolerated).
	switch mime {
	case "audio/mp3", "audio/mpeg", "audio/aac", "audio/flac", "audio/x-flac", "audio/x-m4a":
		if len(codecs) > 0 {
			if mime == "audio/mpeg" && len(codecs) == 1 && codecs[0] == "mp3" {
				return "probably"
			}
			return ""
		}
		return "probably"
	}
	allowed := map[string][]string{
		"audio/webm": {"opus", "vorbis"},
		"video/webm": {"vp8", "vp8.0", "vp9", "vp9.0", "av1", "opus", "vorbis"},
		"audio/ogg":  {"opus", "vorbis", "flac"},
		"video/ogg":  {"theora", "opus", "vorbis", "flac"},
		"audio/wav":  {"1"},
		"audio/mp4":  {"mp4a.40.2", "mp4a.40.5", "mp4a.67", "mp4a.40.29", "flac", "opus", "mp3"},
		"video/mp4":  {"avc1.*", "mp4a.40.2", "mp4a.40.5", "mp4a.67", "mp4a.40.29", "flac", "opus", "vp9", "av01.*", "hev1.*", "hvc1.*"},
	}
	list, ok := allowed[mime]
	if !ok {
		return ""
	}
	if len(codecs) == 0 {
		if hasCodecs {
			return "maybe"
		}
		return "maybe"
	}
	result := "probably"
	for _, cd := range codecs {
		switch codecSupport(list, cd) {
		case "":
			return ""
		case "maybe":
			result = "maybe"
		}
	}
	return result
}

// codecSupport matches one codec against a container's codec list:
// "probably" for a full match, "maybe" for one without its profile.
func codecSupport(list []string, cd string) string {
	for _, a := range list {
		if strings.HasSuffix(a, ".*") {
			if prefix := strings.TrimSuffix(a, "*"); strings.HasPrefix(cd, prefix) && len(cd) > len(prefix) {
				return "probably"
			}
		} else if cd == a {
			return "probably"
		}
	}
	for _, a := range list {
		if cd == strings.TrimSuffix(a, ".*") || strings.HasPrefix(a, cd+".") {
			return "maybe"
		}
	}
	return ""
}

func (c *Context) installHTMLMedia(media, audio, video *class) {
	for i, k := range []string{"NETWORK_EMPTY", "NETWORK_IDLE", "NETWORK_LOADING", "NETWORK_NO_SOURCE"} {
		media.constant(k, i)
	}
	for i, k := range []string{"HAVE_NOTHING", "HAVE_METADATA", "HAVE_CURRENT_DATA", "HAVE_FUTURE_DATA", "HAVE_ENOUGH_DATA"} {
		media.constant(k, i)
	}
	c.reflectURL(media, "src", "src")
	c.reflectCrossOrigin(media)
	c.reflectEnumerated(media, "preload", "preload", []string{"none", "metadata", "auto"}, "metadata", "metadata")
	media.accessor("preload", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		if v, ok := getAttr(n, "preload"); ok && v == "" {
			return js.Str("auto"), nil
		}
		return c.enumValue(n, "preload", []string{"none", "metadata", "auto"}, "metadata", "metadata"), nil
	}, func(this js.Value, v js.Value) error {
		c.setAttribute(c.thisElement(this), "preload", toStr(v))
		return nil
	})
	media.getter("currentSrc", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		if v, ok := getAttr(n, "src"); ok && v != "" {
			return js.Str(c.reflectedURL(n, "src")), nil
		}
		for _, s := range elementChildrenTag(n, "source") {
			if v, ok := getAttr(s, "src"); ok && v != "" {
				return js.Str(c.reflectedURL(s, "src")), nil
			}
		}
		return js.Str(""), nil
	})
	// srcObject takes a MediaStream or MediaSourceHandle, which scout has
	// neither of: it stays null.
	media.accessor("srcObject", func(this js.Value) (js.Value, error) { return js.Null, nil }, func(this js.Value, v js.Value) error {
		if isNullish(v) {
			return nil
		}
		return js.TypeError("Failed to set the 'srcObject' property on 'HTMLMediaElement': The provided value is not of type '(MediaSourceHandle or MediaStream)'.")
	})
	media.getter("error", func(this js.Value) (js.Value, error) { return js.Null, nil })
	media.getter("paused", func(this js.Value) (js.Value, error) { return js.Bool(c.media(c.thisElement(this)).paused), nil })
	media.getter("ended", func(this js.Value) (js.Value, error) { return js.Bool(false), nil })
	media.getter("seeking", func(this js.Value) (js.Value, error) { return js.Bool(false), nil })
	media.getter("duration", func(this js.Value) (js.Value, error) { return js.Number(math.NaN()), nil })
	media.getter("readyState", func(this js.Value) (js.Value, error) {
		return js.Int(int64(c.media(c.thisElement(this)).readyState)), nil
	})
	media.getter("networkState", func(this js.Value) (js.Value, error) {
		return js.Int(int64(c.media(c.thisElement(this)).networkState)), nil
	})
	for _, name := range []string{"buffered", "seekable", "played"} {
		media.getter(name, func(this js.Value) (js.Value, error) {
			c.thisElement(this)
			return c.newTimeRanges(nil), nil
		})
	}
	media.accessor("currentTime", func(this js.Value) (js.Value, error) { return js.Number(c.media(c.thisElement(this)).currentTime), nil },
		func(this js.Value, v js.Value) error {
			c.media(c.thisElement(this)).currentTime = c.finiteDouble(v)
			return nil
		})
	media.accessor("volume", func(this js.Value) (js.Value, error) { return js.Number(c.media(c.thisElement(this)).volume), nil },
		func(this js.Value, v js.Value) error {
			n := c.thisElement(this)
			f := c.finiteDouble(v)
			if f < 0 || f > 1 {
				return js.DOMException("IndexSizeError", "The volume provided is outside the range [0, 1].")
			}
			if m := c.media(n); m.volume != f {
				m.volume = f
				c.queueMediaEvent(n, "volumechange")
			}
			return nil
		})
	media.accessor("muted", func(this js.Value) (js.Value, error) { return js.Bool(c.media(c.thisElement(this)).muted), nil },
		func(this js.Value, v js.Value) error {
			n := c.thisElement(this)
			if m := c.media(n); m.muted != v.Truthy() {
				m.muted = v.Truthy()
				c.queueMediaEvent(n, "volumechange")
			}
			return nil
		})
	media.accessor("playbackRate", func(this js.Value) (js.Value, error) { return js.Number(c.media(c.thisElement(this)).rate), nil },
		func(this js.Value, v js.Value) error {
			n := c.thisElement(this)
			if m := c.media(n); m.rate != c.finiteDouble(v) {
				m.rate = c.finiteDouble(v)
				c.queueMediaEvent(n, "ratechange")
			}
			return nil
		})
	media.accessor("defaultPlaybackRate", func(this js.Value) (js.Value, error) {
		return js.Number(c.media(c.thisElement(this)).defRate), nil
	}, func(this js.Value, v js.Value) error {
		c.media(c.thisElement(this)).defRate = c.finiteDouble(v)
		return nil
	})
	media.accessor("preservesPitch", func(this js.Value) (js.Value, error) {
		return js.Bool(c.media(c.thisElement(this)).preservePitch), nil
	}, func(this js.Value, v js.Value) error {
		c.media(c.thisElement(this)).preservePitch = v.Truthy()
		return nil
	})
	c.reflectBool(media, "autoplay", "autoplay")
	c.reflectBool(media, "loop", "loop")
	c.reflectBool(media, "controls", "controls")
	c.reflectBool(media, "defaultMuted", "muted")
	media.method("play", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		m := c.media(n)
		if m.paused {
			m.paused = false
			m.readyState = 4
			m.networkState = 1
			c.dispatchSimple(c.wrap(n), "play", false, false)
			c.dispatchSimple(c.wrap(n), "playing", false, false)
		}
		return c.resolvedPromise(js.Undefined), nil
	})
	media.method("pause", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		if m := c.media(n); !m.paused {
			m.paused = true
			c.dispatchSimple(c.wrap(n), "pause", false, false)
		}
		return js.Undefined, nil
	})
	media.method("load", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		m := c.media(n)
		if m.networkState != 0 {
			c.dispatchSimple(c.wrap(n), "emptied", false, false)
		}
		m.paused, m.readyState, m.networkState, m.currentTime = true, 0, 0, 0
		return js.Undefined, nil
	})
	media.method("canPlayType", func(call *js.Call) (js.Value, error) { return js.Str(canPlayType(call.String(0))), nil })
	// Chrome's: controlsList, Remote Playback's attribute, lazy loading,
	// Encrypted Media (no key systems) and Audio Output Devices (only the
	// default output); remote is media.js's.
	media.accessor("controlsList", func(this js.Value) (js.Value, error) {
		return c.tokenList(c.thisElement(this), "controlslist"), nil
	}, func(this js.Value, v js.Value) error { // [PutForwards=value]
		c.setAttribute(c.thisElement(this), "controlslist", toStr(v))
		return nil
	})
	c.reflectBool(media, "disableRemotePlayback", "disableremoteplayback")
	c.reflectEnumerated(media, "loading", "loading", []string{"lazy", "eager"}, "eager", "eager")
	media.getter("mediaKeys", func(this js.Value) (js.Value, error) {
		c.thisElement(this)
		return js.Null, nil
	})
	media.method("setMediaKeys", func(call *js.Call) (js.Value, error) {
		c.thisElement(call.This())
		if call.Len() < 1 {
			return c.rejectedPromise(c.realm.NewError(js.KindTypeError, "Failed to execute 'setMediaKeys' on 'HTMLMediaElement': 1 argument required, but only 0 present.").Value()), nil
		}
		if !call.Arg(0).IsNull() {
			return c.rejectedPromise(c.realm.NewError(js.KindTypeError, "Failed to execute 'setMediaKeys' on 'HTMLMediaElement': parameter 1 is not of type 'MediaKeys'.").Value()), nil
		}
		return c.resolvedPromise(js.Undefined), nil
	})
	media.getter("sinkId", func(this js.Value) (js.Value, error) {
		return js.Str(c.media(c.thisElement(this)).sinkID), nil
	})
	media.method("setSinkId", func(call *js.Call) (js.Value, error) {
		m := c.media(c.thisElement(call.This()))
		if call.Len() < 1 {
			return c.rejectedPromise(c.realm.NewError(js.KindTypeError, "Failed to execute 'setSinkId' on 'HTMLMediaElement': 1 argument required, but only 0 present.").Value()), nil
		}
		id := call.String(0)
		if id != "" && id != "default" {
			return c.rejectedPromise(c.domExceptionValue("SecurityError", "No permission to use requested device")), nil
		}
		m.sinkID = id
		return c.resolvedPromise(js.Undefined), nil
	})
	for _, k := range []string{"webkitAudioDecodedByteCount", "webkitVideoDecodedByteCount"} {
		media.getter(k, func(this js.Value) (js.Value, error) {
			c.thisElement(this)
			return js.Int(0), nil
		})
	}
	c.defineHandlerProps(media.proto, []string{"encrypted", "waitingforkey"})

	c.reflectURL(video, "poster", "poster")
	c.reflectULong(video, "width", "width", 0, false)
	c.reflectULong(video, "height", "height", 0, false)
	c.reflectBool(video, "playsInline", "playsinline")
	c.reflectBool(video, "disablePictureInPicture", "disablepictureinpicture")
	for _, k := range []string{"webkitDecodedFrameCount", "webkitDroppedFrameCount"} {
		video.getter(k, func(this js.Value) (js.Value, error) {
			c.thisElement(this)
			return js.Int(0), nil
		})
	}
	c.defineHandlerProps(video.proto, []string{"enterpictureinpicture", "leavepictureinpicture"})
	video.getter("videoWidth", func(this js.Value) (js.Value, error) { return js.Int(0), nil })
	video.getter("videoHeight", func(this js.Value) (js.Value, error) { return js.Int(0), nil })

	c.legacyFactory("Audio", audio.proto, func(call *js.Call) *html.Node {
		n := c.createHTMLElement("audio")
		setAttrRaw(n, "preload", "auto")
		if src := call.Arg(0); !src.IsUndefined() {
			setAttrRaw(n, "src", toStr(src))
		}
		return n
	})

	tr := c.defineClass("TimeRanges", nil, nil)
	tr.getter("length", func(this js.Value) (js.Value, error) { return js.Int(int64(len(c.timeRanges(this)) / 2)), nil })
	for i, name := range []string{"start", "end"} {
		i := i
		tr.method(name, func(call *js.Call) (js.Value, error) {
			r := c.timeRanges(call.This())
			k := int64(toUint32(call.Arg(0)))
			if k >= int64(len(r)/2) {
				return js.Undefined, js.DOMException("IndexSizeError", "The index provided is greater than or equal to the number of ranges.")
			}
			return js.Number(r[2*k+int64(i)]), nil
		})
	}
}

// newTimeRanges creates a TimeRanges object; r holds start/end pairs.
func (c *Context) newTimeRanges(r []float64) js.Value {
	o := c.classes["TimeRanges"].instance()
	hs := c.hstate()
	if hs.timeRanges == nil {
		hs.timeRanges = map[*js.Object][]float64{}
	}
	hs.timeRanges[o] = r
	return o.Value()
}

func (c *Context) timeRanges(this js.Value) []float64 {
	o, _ := asObj(this)
	r, ok := c.hstate().timeRanges[o]
	if !ok {
		c.throwType("Illegal invocation")
	}
	return r
}

// queueMediaEvent fires a simple event at a media element from a task.
func (c *Context) queueMediaEvent(n *html.Node, typ string) {
	c.addTimer(newFn(c.realm, "", func(*js.Call) (js.Value, error) {
		c.dispatchSimple(c.wrap(n), typ, false, false)
		return js.Undefined, nil
	}), 0, false, nil)
}
