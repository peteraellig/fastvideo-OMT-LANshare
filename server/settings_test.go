package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOldSettingsFileKeepsWorking(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	os.WriteFile(file, []byte(`{"size":"720p","codec":"h265","bandwidth":"low","port":8895,"name":"studio"}`), 0o644)
	s := loadSettings(file)
	if s.Size != "720p" || s.Codec != "h265" || s.Name != "studio" || s.FPS != "source" || s.Rates["h265/720p"] != 6 {
		t.Fatalf("old file not taken over: %+v", s)
	}
	if got := s.bitrate(); got != 3_000_000 {
		t.Fatalf("bitrate %d, want 3000000", got)
	}
}

func TestDefaultRates(t *testing.T) {
	s := loadSettings(filepath.Join(t.TempDir(), "missing.json"))
	want := map[string]float64{"h264/proxy": 2, "h264/720p": 8, "h264/1080p": 10, "h264/UHD": 30,
		"h265/proxy": 1.5, "h265/720p": 6, "h265/1080p": 7, "h265/UHD": 25}
	for key, value := range want {
		if s.Rates[key] != value {
			t.Errorf("%s: %g, want %g", key, s.Rates[key], value)
		}
	}
	if s.Size != "1080p" || s.Codec != "h264" || s.Bandwidth != "normal" || s.bitrate() != 10_000_000 {
		t.Fatalf("fresh settings send %d bit/s with %s %s %s", s.bitrate(), s.Size, s.Codec, s.Bandwidth)
	}
}

func TestSavedRatesStay(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	os.WriteFile(file, []byte(`{"size":"1080p","codec":"h264","bandwidth":"normal","port":8895,"name":"studio","rates":{"h264/1080p":14}}`), 0o644)
	s := loadSettings(file)
	if s.Rates["h264/1080p"] != 14 || s.Rates["h264/UHD"] != 30 {
		t.Fatalf("saved rate replaced or missing default: %v", s.Rates)
	}
}

func TestBitrateAndLimits(t *testing.T) {
	s := loadSettings(filepath.Join(t.TempDir(), "missing.json"))
	s.Size, s.Codec, s.Bandwidth, s.FPS = "proxy", "h264", "normal", "30"
	if !s.valid() || s.bitrate() != 2_000_000 {
		t.Fatalf("proxy: valid %v, bitrate %d", s.valid(), s.bitrate())
	}
	s.Size, s.Bandwidth = "UHD", "high"
	s.Rates["h264/UHD"] = 60
	if s.bitrate() != maxRate*1e6 {
		t.Fatalf("not capped: %d", s.bitrate())
	}
	s.Rates["h264/UHD"] = 0.1
	if s.valid() {
		t.Fatal("rate below the minimum accepted")
	}
	s.Rates["h264/UHD"] = 40
	s.Rates["h264/8K"] = 50
	if s.valid() {
		t.Fatal("unknown size accepted")
	}
}
