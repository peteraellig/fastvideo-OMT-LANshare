package main

// One browser: its WebRTC connection, send queues and audio choice.
// Clock mapping (common A/V sender reports) and video pacing follow the FastVideo Native gateway.

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

const (
	videoQueueLength = 8 // pictures; a slower viewer loses them and continues with the next keyframe
	rtpOffset        = 0x40000000
)

type audioPacket struct {
	pts     int64
	ntp     uint64
	payload []byte
}

type clockPair struct {
	rtp uint32
	ntp uint64
}

// mediaClock rewrites the sender reports with the source time of the last packet sent.
type mediaClock struct {
	interceptor.NoOp
	mu    sync.RWMutex
	pairs map[uint32]clockPair
}

func (c *mediaClock) NewInterceptor(string) (interceptor.Interceptor, error) { return c, nil }

func (c *mediaClock) BindRTCPWriter(writer interceptor.RTCPWriter) interceptor.RTCPWriter {
	return interceptor.RTCPWriterFunc(func(packets []rtcp.Packet, attributes interceptor.Attributes) (int, error) {
		out := make([]rtcp.Packet, 0, len(packets)*2)
		c.mu.RLock()
		for _, p := range packets {
			sr, ok := p.(*rtcp.SenderReport)
			if !ok {
				out = append(out, p)
				continue
			}
			pair, known := c.pairs[sr.SSRC]
			if !known {
				continue
			}
			changed := *sr
			changed.RTPTime, changed.NTPTime = pair.rtp, pair.ntp
			out = append(out, &changed, &rtcp.SourceDescription{Chunks: []rtcp.SourceDescriptionChunk{{Source: sr.SSRC,
				Items: []rtcp.SourceDescriptionItem{{Type: rtcp.SDESCNAME, Text: "fvb"}}}}})
		}
		c.mu.RUnlock()
		if len(out) == 0 {
			return 0, nil
		}
		return writer.Write(out, attributes)
	})
}

func (c *mediaClock) set(ssrc, timestamp uint32, ntp uint64) {
	c.mu.Lock()
	c.pairs[ssrc] = clockPair{timestamp, ntp}
	c.mu.Unlock()
}

func ntpTime(t time.Time) uint64 {
	seconds := uint64(t.Unix()) + 2208988800
	return seconds<<32 | (uint64(t.Nanosecond())<<32)/1_000_000_000
}

type viewer struct {
	id, remote string
	channel    *channel
	pc         *webrtc.PeerConnection
	video      *webrtc.TrackLocalStaticRTP
	audio      *webrtc.TrackLocalStaticRTP
	clock      *mediaClock
	ssrc       [2]uint32
	videoOut   chan *videoFrame
	audioOut   chan *audioPacket
	needsKey   bool // guarded by channel.mu
	choice     atomic.Value
	connected  atomic.Bool
	seen       atomic.Int64 // last request of the page
	done       chan struct{}
	once       sync.Once
}

func (v *viewer) selected() selection { return v.choice.Load().(selection) }
func (v *viewer) touch()              { v.seen.Store(time.Now().UnixNano()) }

// queueVideo is called with channel.mu held; true means a keyframe is needed.
func (v *viewer) queueVideo(f *videoFrame) bool {
	if !v.connected.Load() {
		return false
	}
	if v.needsKey && !f.key {
		return true
	}
	select {
	case v.videoOut <- f:
		v.needsKey = false
		return false
	default:
		for len(v.videoOut) > 0 {
			select {
			case <-v.videoOut:
			default:
			}
		}
		v.needsKey = true
		return true
	}
}

func (v *viewer) queueAudio(a *audioPacket) {
	select {
	case v.audioOut <- a:
	default:
	}
}

func (v *viewer) sendVideo(pacer *videoPacer) {
	var sequence uint16
	for {
		select {
		case <-v.done:
			return
		case f := <-v.videoOut:
			timestamp := uint32(f.pts) + rtpOffset
			var backlog int
			for _, p := range f.payloads {
				backlog += len(p)
			}
			for i, payload := range f.payloads {
				if wait := pacer.wait(time.Now(), len(payload), int64(backlog)); wait >= pacingMinSleep {
					time.Sleep(wait)
				}
				backlog -= len(payload)
				sequence++
				err := v.video.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: sequence, Timestamp: timestamp,
					Marker: i == len(f.payloads)-1}, Payload: payload})
				if err != nil {
					return
				}
				sentBytes.Add(uint64(len(payload) + packetOverhead))
			}
			v.clock.set(v.ssrc[0], timestamp, f.ntp)
		}
	}
}

func (v *viewer) sendAudio() {
	var sequence uint16
	for {
		select {
		case <-v.done:
			return
		case a := <-v.audioOut:
			timestamp := uint32(a.pts) + rtpOffset
			sequence++
			if v.audio.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: sequence, Timestamp: timestamp}, Payload: a.payload}) != nil {
				return
			}
			sentBytes.Add(uint64(len(a.payload) + packetOverhead))
			v.clock.set(v.ssrc[1], timestamp, a.ntp)
		}
	}
}

func videoCapability(codec string) webrtc.RTPCodecCapability {
	capability := webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000,
		SDPFmtpLine:  "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=640020",
		RTCPFeedback: []webrtc.RTCPFeedback{{Type: "nack"}, {Type: "nack", Parameter: "pli"}, {Type: "ccm", Parameter: "fir"}}}
	if codec == "h265" {
		capability.MimeType, capability.SDPFmtpLine = webrtc.MimeTypeH265, ""
	}
	return capability
}

var opusCapability = webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2,
	SDPFmtpLine: "minptime=10;useinbandfec=1;stereo=1;sprop-stereo=1"}

func supportsCodec(offer, codec string) bool {
	return strings.Contains(strings.ToUpper(offer), " "+strings.ToUpper(codec)+"/90000")
}

// connect answers the browser's offer. The returned viewer still has to be added to its channel.
func connect(offer, codec string, mux ice.UDPMux, pacingBps int, s selection, c *channel, closed func(*viewer)) (*viewer, string, error) {
	random := make([]byte, 16)
	rand.Read(random)
	v := &viewer{id: hex.EncodeToString(random), channel: c, needsKey: true, clock: &mediaClock{pairs: map[uint32]clockPair{}},
		videoOut: make(chan *videoFrame, videoQueueLength), audioOut: make(chan *audioPacket, 16), done: make(chan struct{})}
	v.choice.Store(s)
	v.touch()

	media := &webrtc.MediaEngine{}
	if err := media.RegisterCodec(webrtc.RTPCodecParameters{RTPCodecCapability: videoCapability(codec), PayloadType: 111}, webrtc.RTPCodecTypeVideo); err != nil {
		return nil, "", err
	}
	if err := media.RegisterCodec(webrtc.RTPCodecParameters{RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeRTX, ClockRate: 90000, SDPFmtpLine: "apt=111"}, PayloadType: 112}, webrtc.RTPCodecTypeVideo); err != nil {
		return nil, "", err
	}
	if err := media.RegisterCodec(webrtc.RTPCodecParameters{RTPCodecCapability: opusCapability, PayloadType: 109}, webrtc.RTPCodecTypeAudio); err != nil {
		return nil, "", err
	}
	registry := &interceptor.Registry{}
	registry.Add(v.clock) // must precede the report generator
	if err := webrtc.RegisterDefaultInterceptors(media, registry); err != nil {
		return nil, "", err
	}
	settings := webrtc.SettingEngine{}
	settings.SetICEUDPMux(mux)
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	api := webrtc.NewAPI(webrtc.WithMediaEngine(media), webrtc.WithInterceptorRegistry(registry), webrtc.WithSettingEngine(settings))
	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return nil, "", err
	}
	v.pc = pc
	fail := func(err error) (*viewer, string, error) {
		pc.Close()
		return nil, "", err
	}
	if v.video, err = webrtc.NewTrackLocalStaticRTP(videoCapability(codec), "video", "fvb"); err != nil {
		return fail(err)
	}
	if v.audio, err = webrtc.NewTrackLocalStaticRTP(opusCapability, "audio", "fvb"); err != nil {
		return fail(err)
	}
	if err = pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: offer}); err != nil {
		return fail(err)
	}
	var senders []*webrtc.RTPSender
	for kind, track := range []*webrtc.TrackLocalStaticRTP{v.video, v.audio} {
		sender, err := pc.AddTrack(track)
		if err != nil {
			return fail(err)
		}
		encodings := sender.GetParameters().Encodings
		if len(encodings) == 0 {
			return fail(errors.New("media sender has no encoding"))
		}
		v.ssrc[kind] = uint32(encodings[0].SSRC)
		senders = append(senders, sender)
	}
	for _, sender := range senders {
		go v.feedback(sender)
	}
	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		switch state {
		case webrtc.PeerConnectionStateConnected:
			v.connected.Store(true)
			v.channel.requestKey()
		case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
			closed(v)
		}
	})
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		return fail(err)
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err = pc.SetLocalDescription(answer); err != nil {
		return fail(err)
	}
	select {
	case <-gathered:
	case <-time.After(5 * time.Second):
		return fail(errors.New("ICE timeout"))
	}
	go v.sendVideo(newVideoPacer(pacingBps))
	go v.sendAudio()
	return v, pc.LocalDescription().SDP, nil
}

// feedback turns "picture lost" messages of the browser into keyframe requests.
func (v *viewer) feedback(sender *webrtc.RTPSender) {
	for {
		packets, _, err := sender.ReadRTCP()
		if err != nil {
			return
		}
		for _, p := range packets {
			switch p.(type) {
			case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
				v.channel.requestKey()
			}
		}
	}
}

func (v *viewer) close() {
	v.once.Do(func() {
		close(v.done)
		go v.pc.Close()
	})
}
