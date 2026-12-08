package main

// One watched source: one fvb-media process (receive, GPU scale and encode), shared by all its viewers.

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pion/rtp/codecs"

	"fvb2/opus"
)

const (
	payloadMax = 1180
	keyGap     = 500 * time.Millisecond
	opusBps    = 256000
)

type format struct {
	Width      int     `json:"width"`
	Height     int     `json:"height"`
	FPS        float64 `json:"fps"`
	Interlaced bool    `json:"interlaced"`
	OutWidth   int     `json:"out_width"`
	OutHeight  int     `json:"out_height"`
}

type videoFrame struct {
	key      bool
	pts      int64
	ntp      uint64
	payloads [][]byte
}

type channel struct {
	id, name, codec, encoding string // id: source and encoding; encoding: settings.encoding() it was started with
	proxy                     bool   // the small picture (640x360)
	cmd                   *exec.Cmd
	stdin                 io.WriteCloser
	audio                 chan audioBlock
	done                  chan struct{}

	mu       sync.Mutex
	viewers  map[*viewer]bool
	format   *format
	channels int
	epoch    time.Time // wall time of source time 0, common to audio and video
	lastSeen time.Time // last picture
	times    []time.Time
	err      string
	dead     bool
	lastKey  time.Time
	keyTimer *time.Timer
}

func startChannel(mediaExe, id, name, address string, current settings, onDead func(*channel)) (*channel, error) {
	codec := current.Codec
	mediaCodec := map[string]string{"h264": "h264", "h265": "hevc"}[codec]
	s := sizes[current.Size]
	args := []string{address, mediaCodec, strconv.Itoa(s.width), strconv.Itoa(s.height), strconv.Itoa(current.bitrate()),
		strconv.Itoa(frameRates[current.FPS])}
	if current.Size == "proxy" {
		args = append(args, "proxy") // the OMT sender is asked for low quality
	}
	cmd := exec.Command(mediaExe, args...)
	hidden(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, fmt.Errorf("media process: %w", err)
	}
	c := &channel{id: id, name: name, codec: codec, encoding: current.encoding(), proxy: current.Size == "proxy", cmd: cmd, stdin: stdin,
		audio: make(chan audioBlock, 256), done: make(chan struct{}), viewers: map[*viewer]bool{}}
	errorsDone := make(chan struct{})
	go func() {
		defer close(errorsDone)
		lines := bufio.NewScanner(stderr)
		for lines.Scan() {
			line := lines.Text()
			if message, ok := strings.CutPrefix(line, "MEDIA_ERROR "); ok {
				c.mu.Lock()
				c.err = message
				c.mu.Unlock()
			}
			if !strings.HasPrefix(line, "OMT ") && !strings.HasPrefix(line, " ") { // libomt logs with stack traces
				log.Printf("%s: %s", name, line)
			}
		}
		io.Copy(io.Discard, stderr)
	}()
	go c.sendAudio()
	go func() {
		err := c.read(bufio.NewReaderSize(stdout, 1<<20))
		if err != nil && !errors.Is(err, io.EOF) {
			log.Printf("%s: %v", name, err)
		}
		cmd.Process.Kill() // harmless if it has ended
		<-errorsDone
		cmd.Wait()
		c.mu.Lock()
		c.dead = true
		if c.err == "" {
			c.err = "Source stopped."
		}
		c.mu.Unlock()
		close(c.done)
		onDead(c)
	}()
	return c, nil
}

func (c *channel) read(r io.Reader) error {
	var h264 codecs.H264Payloader
	var h265 codecs.H265Payloader
	var align aligner
	header := make([]byte, 20)
	for {
		if _, err := io.ReadFull(r, header); err != nil {
			return err
		}
		size := binary.BigEndian.Uint32(header[16:])
		if string(header[:4]) != "FVN1" || size == 0 || size > 16<<20 {
			return errors.New("invalid data from the media process")
		}
		data := make([]byte, size)
		if _, err := io.ReadFull(r, data); err != nil {
			return err
		}
		pts := int64(binary.BigEndian.Uint64(header[8:16]))
		switch header[4] {
		case 0:
			var payloads [][]byte
			if c.codec == "h265" {
				payloads = h265.Payload(payloadMax, data)
			} else {
				payloads = h264.Payload(payloadMax, data)
			}
			if len(payloads) == 0 {
				continue
			}
			c.video(&videoFrame{key: header[5] == 1, pts: pts, payloads: payloads})
		case 1:
			channels := int(binary.BigEndian.Uint16(header[6:8]))
			if channels < 1 || channels > maxChannels || len(data)%(4*channels) != 0 {
				return errors.New("invalid audio from the media process")
			}
			samples := make([]float32, len(data)/4)
			for i := range samples {
				v := math.Float32frombits(binary.LittleEndian.Uint32(data[i*4:]))
				if v != v { // NaN
					v = 0
				}
				samples[i] = max(-1, min(1, v))
			}
			c.mu.Lock()
			c.channels = channels
			c.mu.Unlock()
			for _, block := range align.add(pts, channels, samples) {
				select {
				case c.audio <- block:
				default:
				}
			}
		case 2:
			f := &format{}
			if err := json.Unmarshal(data, f); err != nil {
				return err
			}
			c.mu.Lock()
			c.format = f
			c.mu.Unlock()
		}
	}
}

func (c *channel) video(f *videoFrame) {
	now := time.Now()
	c.mu.Lock()
	if c.epoch.IsZero() {
		c.epoch = now.Add(-time.Duration(f.pts) * time.Second / 90000)
	}
	f.ntp = ntpTime(c.epoch.Add(time.Duration(f.pts) * time.Second / 90000))
	c.lastSeen = now
	c.times = append(c.times, now)
	if len(c.times) > 100 {
		c.times = c.times[1:]
	}
	wantKey := false
	for v := range c.viewers {
		wantKey = v.queueVideo(f) || wantKey
	}
	c.mu.Unlock()
	if wantKey {
		c.requestKey()
	}
}

// sendAudio sends the 20 ms blocks at their time and encodes each wanted channel choice once.
func (c *channel) sendAudio() {
	var clock audioClock
	encoders := map[selection]*opus.Encoder{}
	defer func() {
		for _, e := range encoders {
			e.Close()
		}
	}()
	for {
		var block audioBlock
		select {
		case <-c.done:
			return
		case block = <-c.audio:
		}
		at, drop := clock.schedule(time.Now(), block)
		if drop {
			continue
		}
		if wait := time.Until(at); wait > 0 {
			select {
			case <-c.done:
				return
			case <-time.After(wait):
			}
		}
		c.mu.Lock()
		epoch := c.epoch
		wanted := map[selection][]*viewer{}
		for v := range c.viewers {
			if v.connected.Load() {
				s := v.selected()
				wanted[s] = append(wanted[s], v)
			}
		}
		c.mu.Unlock()
		if epoch.IsZero() {
			continue
		}
		ntp := ntpTime(epoch.Add(time.Duration(block.pts) * time.Second / audioRate))
		for s, viewers := range wanted {
			e := encoders[s]
			if e == nil {
				var err error
				e, err = opus.NewEncoder(opus.Config{Rate: audioRate, Channels: 2, Application: "lowdelay",
					BitrateBps: opusBps, FrameMs: 20, VBR: true, Complexity: 10})
				if err != nil {
					log.Printf("%s: %v", c.name, err)
					return
				}
				encoders[s] = e
			}
			packet, err := e.EncodeFloat(stereo(block.samples, block.channels, s))
			if err != nil {
				log.Printf("%s: %v", c.name, err)
				continue
			}
			for _, v := range viewers {
				v.queueAudio(&audioPacket{pts: block.pts, ntp: ntp, payload: packet})
			}
		}
	}
}

// requestKey asks the encoder for a keyframe, at most two per second.
func (c *channel) requestKey() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.keyTimer != nil || c.dead {
		return
	}
	c.keyTimer = time.AfterFunc(max(0, keyGap-time.Since(c.lastKey)), func() {
		c.mu.Lock()
		c.keyTimer, c.lastKey = nil, time.Now()
		c.mu.Unlock()
		io.WriteString(c.stdin, "keyframe\n")
	})
}

func (c *channel) add(v *viewer) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.dead {
		return false
	}
	c.viewers[v] = true
	return true
}

// remove returns the number of viewers left.
func (c *channel) remove(v *viewer) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.viewers, v)
	return len(c.viewers)
}

func (c *channel) stop() {
	io.WriteString(c.stdin, "stop\n")
	c.stdin.Close()
	select {
	case <-c.done:
	case <-time.After(3 * time.Second):
		c.cmd.Process.Kill()
	}
}

type status struct {
	Running  bool           `json:"running"`
	Error    string         `json:"error,omitempty"`
	Signal   bool           `json:"signal"`
	Channels int            `json:"channels"`
	Input    map[string]any `json:"input"`
	Size     []int          `json:"size"`
	FPS      float64        `json:"source_fps"`
	Codec    string         `json:"codec"`
}

func (c *channel) status() status {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := status{Running: !c.dead, Signal: !c.dead && !c.lastSeen.IsZero() && time.Since(c.lastSeen) < 2*time.Second,
		Channels: c.channels, Codec: c.codec}
	if c.dead {
		s.Error = c.err
	}
	if f := c.format; f != nil {
		scan := ""
		if f.Interlaced {
			scan = "interlaced"
		}
		s.Input = map[string]any{"width": f.Width, "height": f.Height, "fps": f.FPS, "scan": scan}
		s.Size = []int{f.OutWidth, f.OutHeight}
	}
	if n := len(c.times); n > 1 && s.Signal {
		s.FPS = math.Round(float64(n-1)/c.times[n-1].Sub(c.times[0]).Seconds()*10) / 10
	}
	return s
}
