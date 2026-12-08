package main

import "time"

// videoPacer spreads one viewer's video packets instead of writing a whole
// picture in one burst. Mobile links and their policers lose packets from
// keyframe bursts; the lost packets then cause PLI -> another large keyframe.
//
// Ordinary pictures fit the burst allowance and are not delayed. The rate
// rises with the viewer's unsent backlog, so pacing never holds more than
// roughly maxBacklog of video: a large keyframe is stretched over that window,
// not queued behind a fixed rate. Audio is not paced.
type videoPacer struct {
	baseBytesPerSec float64
	burstBytes      float64
	maxBacklog      time.Duration
	tokens          float64
	held            float64 // drain rate held while a backlog is being sent
	last            time.Time
}

const (
	pacingBurstBytes = 16 * 1200 // about 16 RTP packets: a normal P picture passes unpaced
	pacingMaxBacklog = 60 * time.Millisecond
	pacingMinSleep   = time.Millisecond
)

func newVideoPacer(bitsPerSecond int) *videoPacer {
	if bitsPerSecond <= 0 {
		return nil
	}
	return &videoPacer{baseBytesPerSec: float64(bitsPerSecond) / 8, burstBytes: pacingBurstBytes, maxBacklog: pacingMaxBacklog, tokens: pacingBurstBytes}
}

// rate is the current send rate in bytes per second for the given unsent backlog.
// The rate needed to drain the backlog within maxBacklog is held until the
// backlog has been sent: recomputing it from the shrinking backlog would make
// the drain asymptotic and a large keyframe would take far longer than the bound.
func (p *videoPacer) rate(size int, backlogBytes int64) float64 {
	if drain := float64(backlogBytes) / p.maxBacklog.Seconds(); drain > p.held {
		p.held = drain
	}
	r := p.baseBytesPerSec
	if p.held > r {
		r = p.held
	}
	if backlogBytes <= int64(size) {
		p.held = 0 // last packet of this backlog: the next burst starts fresh
	}
	return r
}

// wait returns how long to wait before sending a packet of size bytes.
// backlogBytes includes this packet and everything still queued for the viewer.
func (p *videoPacer) wait(now time.Time, size int, backlogBytes int64) time.Duration {
	r := p.rate(size, backlogBytes)
	if !p.last.IsZero() {
		if elapsed := now.Sub(p.last).Seconds(); elapsed > 0 {
			p.tokens += elapsed * r
		}
	}
	// While a backlog is drained above the base rate, an oversleep (coarse OS
	// timers, scheduling) must be credited in full, otherwise throughput is
	// limited to one burst per real sleep and the bound is missed. The credit
	// never exceeds the bytes still waiting.
	limit := p.burstBytes
	if r > p.baseBytesPerSec && float64(backlogBytes) > limit {
		limit = float64(backlogBytes)
	}
	if p.tokens > limit {
		p.tokens = limit
	}
	p.last = now
	p.tokens -= float64(size)
	if p.tokens >= 0 {
		return 0
	}
	return time.Duration(-p.tokens / r * float64(time.Second))
}

