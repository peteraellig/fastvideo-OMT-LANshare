package opus

// SilencePacket prepares a reusable, independently encoded silent frame. It is
// built only at setup/format changes, never on the audio or network hot path.
// CELT (lowdelay) silence avoids carrying predictive speech state or programme
// samples; Opus packets describe their mode and duration to the receiver.
func SilencePacket(rate, channels int, frameMs float64) ([]byte, error) {
	e, err := NewEncoder(Config{Rate: rate, Channels: channels, FrameMs: frameMs,
		Application: "lowdelay", BitrateBps: 64000, VBR: true, Complexity: 0})
	if err != nil {
		return nil, err
	}
	defer e.Close()
	return e.EncodeFloat(make([]float32, e.FrameSamples()*channels))
}
