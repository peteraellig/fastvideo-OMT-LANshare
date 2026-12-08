package main

import "testing"

func TestSelection(t *testing.T) {
	for code, want := range map[string]selection{"p1": {0, 1}, "p7": {6, 7}, "m1": {0, 0}, "m8": {7, 7}} {
		if got, err := parseSelection(code); err != nil || got != want {
			t.Errorf("%s: %v %v", code, got, err)
		}
	}
	for _, code := range []string{"", "p2", "p9", "m0", "x1", "m12"} {
		if _, err := parseSelection(code); err == nil {
			t.Errorf("%q accepted", code)
		}
	}
}

func TestStereo(t *testing.T) {
	block := []float32{1, 2, 3, 4, 11, 12, 13, 14} // two frames, four channels
	check := func(s selection, channels int, want ...float32) {
		got := stereo(block, channels, s)
		for i, v := range want {
			if got[i] != v {
				t.Fatalf("%v: got %v want %v", s, got, want)
			}
		}
	}
	check(selection{2, 3}, 4, 3, 4, 13, 14)
	check(selection{1, 1}, 4, 2, 2, 12, 12)
	check(selection{6, 7}, 4, 0, 0, 0, 0) // channels the source does not have are silent
	check(selection{0, 1}, 1, 1, 1, 2, 2) // mono source on both sides
}

func TestAligner(t *testing.T) {
	var a aligner
	if got := a.add(0, 2, make([]float32, 1000*2)); len(got) != 1 || got[0].pts != 0 || !got[0].resync {
		t.Fatalf("first block: %d", len(got))
	}
	// 600 samples missing: filled with silence, the clock stays gapless
	got := a.add(1600, 2, make([]float32, 400*2))
	if len(got) != 1 || got[0].pts != 960 || got[0].resync {
		t.Fatalf("after gap: %d %+v", len(got), got)
	}
	// a jump of one second re-aims the timeline
	got = a.add(50000, 2, make([]float32, 960*2))
	if len(got) != 1 || got[0].pts != 50000 || !got[0].resync {
		t.Fatalf("after jump: %d", len(got))
	}
}
