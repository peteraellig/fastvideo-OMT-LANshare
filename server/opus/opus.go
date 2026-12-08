// Package opus wraps libopus (BSD) through its DLL with golang.org/x/sys/windows:
// no cgo, no C compiler. One Encoder or Decoder per stream, never shared between goroutines.
package opus

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Constants from libopus opus_defines.h.
const (
	appVoip         = 2048 // OPUS_APPLICATION_VOIP
	appAudio        = 2049 // OPUS_APPLICATION_AUDIO
	appRestrictedLD = 2051 // OPUS_APPLICATION_RESTRICTED_LOWDELAY

	ctlSetBitrate    = 4002 // OPUS_SET_BITRATE_REQUEST
	ctlSetVBR        = 4006 // OPUS_SET_VBR_REQUEST
	ctlSetComplexity = 4010 // OPUS_SET_COMPLEXITY_REQUEST
	ctlGetLookahead  = 4027 // OPUS_GET_LOOKAHEAD_REQUEST

	maxPacket = 1275 * 3 // generous: one frame is at most 1275 bytes; 60 ms may hold several
)

var (
	loadOnce sync.Once
	loadErr  error
	dll      *windows.DLL
	procs    = map[string]*windows.Proc{}
)

// candidates lists the places where libopus-0.dll is searched, in order:
// next to the EXE, working folder, FASTVIDEO_ROOT, then (for go test) the source
// folder and the working folder upwards to the folder with go.mod.
func candidates() []string {
	var dirs []string
	if exe, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Dir(exe))
	}
	wd, _ := os.Getwd()
	if wd != "" {
		dirs = append(dirs, wd)
	}
	if r := os.Getenv("FASTVIDEO_ROOT"); r != "" {
		dirs = append(dirs, r)
	}
	if _, file, _, ok := runtime.Caller(0); ok {
		dirs = append(dirs, upToGoMod(filepath.Dir(file))...)
	}
	if wd != "" {
		dirs = append(dirs, upToGoMod(wd)...)
	}
	var out []string
	for _, d := range dirs {
		out = append(out, filepath.Join(d, "third_party", "opus", "libopus-0.dll"), filepath.Join(d, "libopus-0.dll"))
	}
	return out
}

// upToGoMod returns dir and its parents up to and including the first folder holding go.mod.
func upToGoMod(dir string) []string {
	var res []string
	for i := 0; i < 16 && dir != ""; i++ {
		res = append(res, dir)
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return res
}

// Load loads libopus once; it returns an error if the DLL or a function is missing.
func Load() error {
	loadOnce.Do(func() {
		var last error
		for _, p := range candidates() {
			if _, err := os.Stat(p); err != nil {
				continue
			}
			d, err := windows.LoadDLL(p)
			if err != nil {
				last = err
				continue
			}
			dll = d
			break
		}
		if dll == nil {
			if last == nil {
				last = errors.New("libopus-0.dll not found (next to the EXE, third_party\\opus, FASTVIDEO_ROOT)")
			}
			loadErr = fmt.Errorf("opus: libopus not loaded: %w", last)
			return
		}
		for _, name := range []string{"opus_encoder_create", "opus_encoder_destroy", "opus_encode_float", "opus_encoder_ctl",
			"opus_decoder_create", "opus_decoder_destroy", "opus_decode_float", "opus_get_version_string"} {
			p, err := dll.FindProc(name)
			if err != nil {
				loadErr = fmt.Errorf("opus: missing function: %w", err)
				return
			}
			procs[name] = p
		}
	})
	return loadErr
}

// Version returns the libopus version string (e.g. "libopus 1.6.1"), or "" if the DLL is not loaded.
func Version() string {
	if Load() != nil {
		return ""
	}
	r, _, _ := procs["opus_get_version_string"].Call()
	if r == 0 {
		return ""
	}
	var s []byte
	for p := r; len(s) < 64; p++ { // static C string inside the DLL
		b := *(*byte)(unsafe.Add(unsafe.Pointer(nil), p)) // address returned by the DLL, not Go memory
		if b == 0 {
			break
		}
		s = append(s, b)
	}
	return string(s)
}

// errText names libopus error codes (opus_defines.h).
func errText(code int32) string {
	switch code {
	case -1:
		return "OPUS_BAD_ARG"
	case -2:
		return "OPUS_BUFFER_TOO_SMALL"
	case -3:
		return "OPUS_INTERNAL_ERROR"
	case -4:
		return "OPUS_INVALID_PACKET"
	case -5:
		return "OPUS_UNIMPLEMENTED"
	case -6:
		return "OPUS_INVALID_STATE"
	case -7:
		return "OPUS_ALLOC_FAIL"
	}
	return "unknown"
}

func opusErr(what string, code int32) error {
	return fmt.Errorf("opus: %s failed: %s (%d)", what, errText(code), code)
}

func validRate(r int) bool {
	switch r {
	case 8000, 12000, 16000, 24000, 48000:
		return true
	}
	return false
}

// Config describes an encoder.
type Config struct {
	Rate        int     // 8000, 12000, 16000, 24000 or 48000
	Channels    int     // 1 or 2
	Application string  // "lowdelay" | "audio" | "voip"
	BitrateBps  int     // e.g. 160000
	FrameMs     float64 // 2.5, 5, 10, 20, 40, 60
	VBR         bool
	Complexity  int // 0-10 (0 is accepted; use 10 for the default)
}

// Encoder is one libopus encoder.
type Encoder struct {
	st       uintptr
	channels int
	frame    int
	lookahd  int
}

// NewEncoder creates and configures an encoder.
func NewEncoder(c Config) (*Encoder, error) {
	if err := Load(); err != nil {
		return nil, err
	}
	if !validRate(c.Rate) {
		return nil, fmt.Errorf("opus: sample rate %d not supported (8000, 12000, 16000, 24000, 48000)", c.Rate)
	}
	if c.Channels != 1 && c.Channels != 2 {
		return nil, fmt.Errorf("opus: channels %d not supported (1 or 2)", c.Channels)
	}
	var app int
	switch c.Application {
	case "lowdelay":
		app = appRestrictedLD
	case "audio":
		app = appAudio
	case "voip":
		app = appVoip
	default:
		return nil, fmt.Errorf("opus: unknown application %q (lowdelay, audio, voip)", c.Application)
	}
	okMs := false
	for _, ms := range []float64{2.5, 5, 10, 20, 40, 60} {
		if c.FrameMs == ms {
			okMs = true
		}
	}
	if !okMs {
		return nil, fmt.Errorf("opus: frame length %v ms not supported (2.5, 5, 10, 20, 40, 60)", c.FrameMs)
	}
	frame := int(math.Round(c.FrameMs * float64(c.Rate) / 1000))
	if c.BitrateBps < 500 || c.BitrateBps > 512000*c.Channels {
		return nil, fmt.Errorf("opus: bitrate %d bit/s out of range (500 .. %d)", c.BitrateBps, 512000*c.Channels)
	}
	if c.Complexity < 0 || c.Complexity > 10 {
		return nil, fmt.Errorf("opus: complexity %d out of range (0-10)", c.Complexity)
	}

	code := new(int32) // heap: libopus writes through this pointer
	st, _, _ := procs["opus_encoder_create"].Call(uintptr(c.Rate), uintptr(c.Channels), uintptr(app), uintptr(unsafe.Pointer(code)))
	runtime.KeepAlive(code)
	if st == 0 || *code != 0 {
		return nil, opusErr("encoder_create", *code)
	}
	e := &Encoder{st: st, channels: c.Channels, frame: frame}
	vbr := uintptr(0)
	if c.VBR {
		vbr = 1
	}
	for _, s := range []struct {
		name string
		req  uintptr
		val  uintptr
	}{
		{"set bitrate", ctlSetBitrate, uintptr(c.BitrateBps)},
		{"set vbr", ctlSetVBR, vbr},
		{"set complexity", ctlSetComplexity, uintptr(c.Complexity)},
	} {
		r, _, _ := procs["opus_encoder_ctl"].Call(st, s.req, s.val)
		if int32(r) != 0 {
			e.Close()
			return nil, opusErr(s.name, int32(r))
		}
	}
	la := new(int32)
	r, _, _ := procs["opus_encoder_ctl"].Call(st, ctlGetLookahead, uintptr(unsafe.Pointer(la)))
	runtime.KeepAlive(la)
	if int32(r) == 0 {
		e.lookahd = int(*la)
	}
	return e, nil
}

// SetBitrate changes the target bitrate of the running encoder (OPUS_SET_BITRATE). It takes effect with the
// next frame; the encoder state, the frame size and the lookahead stay the same, so the stream stays continuous.
func (e *Encoder) SetBitrate(bps int) error {
	if e == nil || e.st == 0 {
		return errors.New("opus: encoder closed")
	}
	if bps < 500 || bps > 512000*e.channels {
		return fmt.Errorf("opus: bitrate %d bit/s out of range (500 .. %d)", bps, 512000*e.channels)
	}
	if r, _, _ := procs["opus_encoder_ctl"].Call(e.st, ctlSetBitrate, uintptr(bps)); int32(r) != 0 {
		return opusErr("set bitrate", int32(r))
	}
	return nil
}

// FrameSamples returns the samples per channel in one frame.
func (e *Encoder) FrameSamples() int { return e.frame }

// Lookahead returns the encoder delay in samples per channel (OPUS_GET_LOOKAHEAD).
func (e *Encoder) Lookahead() int { return e.lookahd }

// EncodeFloat encodes one frame (len(pcm) == FrameSamples()*Channels, interleaved) into a NEW slice.
func (e *Encoder) EncodeFloat(pcm []float32) ([]byte, error) {
	if e == nil || e.st == 0 {
		return nil, errors.New("opus: encoder closed")
	}
	if len(pcm) != e.frame*e.channels {
		return nil, fmt.Errorf("opus: pcm has %d samples, want %d (%d per channel x %d channels)", len(pcm), e.frame*e.channels, e.frame, e.channels)
	}
	buf := make([]byte, maxPacket)
	n, _, _ := procs["opus_encode_float"].Call(e.st, uintptr(unsafe.Pointer(&pcm[0])), uintptr(e.frame),
		uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	runtime.KeepAlive(pcm)
	runtime.KeepAlive(buf)
	if int32(n) < 0 {
		return nil, opusErr("encode_float", int32(n))
	}
	// a packet of exactly its size: subscribers queue many of them, and the 1275-byte scratch buffer must not be kept alive
	out := make([]byte, int32(n))
	copy(out, buf)
	return out, nil
}

// Close frees the encoder; calling it again is harmless.
func (e *Encoder) Close() {
	if e != nil && e.st != 0 {
		procs["opus_encoder_destroy"].Call(e.st)
		e.st = 0
	}
}

// Decoder is one libopus decoder.
type Decoder struct {
	st       uintptr
	channels int
}

// NewDecoder creates a decoder.
func NewDecoder(rate, channels int) (*Decoder, error) {
	if err := Load(); err != nil {
		return nil, err
	}
	if !validRate(rate) {
		return nil, fmt.Errorf("opus: sample rate %d not supported (8000, 12000, 16000, 24000, 48000)", rate)
	}
	if channels != 1 && channels != 2 {
		return nil, fmt.Errorf("opus: channels %d not supported (1 or 2)", channels)
	}
	code := new(int32)
	st, _, _ := procs["opus_decoder_create"].Call(uintptr(rate), uintptr(channels), uintptr(unsafe.Pointer(code)))
	runtime.KeepAlive(code)
	if st == 0 || *code != 0 {
		return nil, opusErr("decoder_create", *code)
	}
	return &Decoder{st: st, channels: channels}, nil
}

// DecodeFloat decodes one packet into out (interleaved) and returns samples per channel.
// A nil or empty packet asks for loss concealment of len(out)/channels samples
// (which must be a multiple of 2.5 ms at the decoder rate).
func (d *Decoder) DecodeFloat(packet []byte, out []float32) (int, error) {
	if d == nil || d.st == 0 {
		return 0, errors.New("opus: decoder closed")
	}
	if len(out) < d.channels {
		return 0, errors.New("opus: output buffer too small")
	}
	perCh := len(out) / d.channels
	var data uintptr
	if len(packet) > 0 {
		data = uintptr(unsafe.Pointer(&packet[0]))
	}
	n, _, _ := procs["opus_decode_float"].Call(d.st, data, uintptr(len(packet)), uintptr(unsafe.Pointer(&out[0])), uintptr(perCh), 0)
	runtime.KeepAlive(packet)
	runtime.KeepAlive(out)
	if int32(n) < 0 {
		return 0, opusErr("decode_float", int32(n))
	}
	return int(int32(n)), nil
}

// Close frees the decoder; calling it again is harmless.
func (d *Decoder) Close() {
	if d != nil && d.st != 0 {
		procs["opus_decoder_destroy"].Call(d.st)
		d.st = 0
	}
}
