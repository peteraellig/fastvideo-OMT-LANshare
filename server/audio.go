package main

// Audio: every source channel arrives as float PCM. It is cut into gapless 20 ms blocks (alignment and pacing
// as in FastVideo Native) and each viewer's choice of two channels is Opus encoded once per choice.

import (
	"errors"
	"time"
)

const (
	audioRate       = 48000
	audioBlockSize  = 960  // 20 ms
	audioTolerance  = 480  // 10 ms: source timestamp jitter is ignored
	audioResyncJump = 9600 // 200 ms: only a real jump re-aims the timeline
	maxChannels     = 8

	audioMaxAge   = 150 * time.Millisecond // older blocks are dropped: latency before completeness
	audioReanchor = time.Second
)

// selection is the pair of source channels (0-based) one viewer listens to.
type selection struct{ left, right int }

// parseSelection: "p1", "p3", "p5", "p7" = stereo pair starting there; "m1".."m8" = that channel on both sides.
func parseSelection(code string) (selection, error) {
	if len(code) == 2 && code[1] >= '1' && code[1] <= '8' {
		first := int(code[1] - '1')
		if code[0] == 'm' {
			return selection{first, first}, nil
		}
		if code[0] == 'p' && first%2 == 0 {
			return selection{first, first + 1}, nil
		}
	}
	return selection{}, errors.New("unknown audio selection")
}

// stereo picks the two channels out of an interleaved block. A mono source plays on both sides;
// a channel the source does not have is silent.
func stereo(block []float32, channels int, s selection) []float32 {
	if channels == 1 && s == (selection{0, 1}) {
		s.right = 0
	}
	frames := len(block) / channels
	out := make([]float32, frames*2)
	for i := 0; i < frames; i++ {
		if s.left < channels {
			out[i*2] = block[i*channels+s.left]
		}
		if s.right < channels {
			out[i*2+1] = block[i*channels+s.right]
		}
	}
	return out
}

type audioBlock struct {
	pts      int64
	channels int
	samples  []float32 // interleaved, audioBlockSize frames
	resync   bool
	queued   time.Time
}

// aligner turns arbitrary source blocks into a gapless sequence of 20 ms blocks.
type aligner struct {
	channels int
	pending  []float32
	pts      int64 // of pending[0]
	resync   bool
}

func (a *aligner) add(pts int64, channels int, in []float32) []audioBlock {
	if channels != a.channels {
		a.channels, a.pending, a.pts, a.resync = channels, nil, pts, true
	}
	next := a.pts + int64(len(a.pending)/channels)
	switch d := pts - next; {
	case d >= -audioTolerance && d <= audioTolerance: // continuous
	case d > audioResyncJump || d < -audioResyncJump:
		a.pending, a.pts, a.resync = nil, pts, true
	case d > 0:
		a.pending = append(a.pending, make([]float32, int(d)*channels)...) // gap: silence
	default:
		in = in[min(int(-d)*channels, len(in)):] // overlap: skip the repeated samples
	}
	a.pending = append(a.pending, in...)
	var out []audioBlock
	size := audioBlockSize * channels
	for len(a.pending) >= size {
		block := append([]float32(nil), a.pending[:size]...)
		out = append(out, audioBlock{pts: a.pts, channels: channels, samples: block, resync: a.resync, queued: time.Now()})
		a.resync = false
		a.pts += audioBlockSize
		a.pending = a.pending[size:]
	}
	return out
}

// audioClock spaces blocks by their PTS, so that a large source block leaves as a steady 20 ms sequence.
type audioClock struct {
	base    time.Time
	pts0    int64
	started bool
}

// schedule returns when the block is to be sent, or drop=true when it would be too old.
func (c *audioClock) schedule(now time.Time, b audioBlock) (at time.Time, drop bool) {
	if !c.started || b.resync {
		c.started, c.base, c.pts0 = true, now, b.pts
		return now, false
	}
	at = c.base.Add(time.Duration(b.pts-c.pts0) * time.Second / audioRate)
	if now.Sub(at) > audioReanchor {
		c.base = c.base.Add(now.Sub(at))
		return now, false
	}
	if at.Sub(b.queued) > audioMaxAge { // the source clock runs faster than this PC's
		c.base = c.base.Add(-audioBlockSize * time.Second / audioRate)
		return at, true
	}
	return at, false
}
