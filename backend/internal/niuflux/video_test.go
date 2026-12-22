package niuflux

import (
	"slices"
	"strconv"
	"testing"
)

func durationCaps() Capabilities {
	caps := Capabilities{Audio: true, DefaultAudio: true}
	for _, format := range formats["video"] {
		caps.Resolutions = append(caps.Resolutions, format.Tier)
	}
	for seconds := 4; seconds <= 15; seconds++ {
		caps.Durations = append(caps.Durations, seconds)
	}
	return caps
}

func TestVideoDefaultAndExplicitSpecifications(t *testing.T) {
	caps := durationCaps()
	upstreamDefault := 10
	caps.DefaultDuration = &upstreamDefault
	for _, tc := range []struct {
		name, tier string
		wishes     Spec
	}{
		{"default", "720p-landscape", nil},
		{"ratio", "720p-21x9", Spec{"ratio": "21:9"}},
		{"portrait", "720p-portrait", Spec{"orientation": "portrait"}},
		{"square", "720p-1x1", Spec{"orientation": "square"}},
		{"quality", "480p-landscape", Spec{"resolution": "480p"}},
		{"exact tier", "720p-portrait", Spec{"resolution": "720p-portrait"}},
		{"exact pixels", "480p-3x4", Spec{"resolution": "480x640"}},
		{"legacy tier", "high", Spec{"resolution": "high"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, err := Assess("video", tc.wishes, caps)
			if err != nil || a.Selected == nil || a.Selected.Tier != tc.tier ||
				a.Selected.Spec["duration"] != "5" || a.Selected.Spec["fps"] != "24" {
				t.Fatalf("unexpected assessment: %+v, %v", a, err)
			}
			for key, value := range a.Requested {
				if tc.wishes[key] != value {
					t.Fatalf("default counted as explicit requirement: %s", key)
				}
			}
			for key := range a.Defaulted {
				if _, explicit := tc.wishes[key]; explicit {
					t.Fatalf("overwrote explicit %s", key)
				}
			}
		})
	}
}

func TestVideoAllDurationsPreserveFrameRateAndAudio(t *testing.T) {
	caps := durationCaps()
	for seconds := 4; seconds <= 15; seconds++ {
		for _, format := range formats["video"] {
			for _, audio := range []string{"true", "false"} {
				wishes := Spec{"resolution": format.Tier, "duration": strconv.Itoa(seconds), "audio": audio}
				a, err := Assess("video", wishes, caps)
				fps := "24"
				if seconds == 10 {
					fps = "24.3"
				}
				if err != nil || a.Selected == nil || a.Selected.Tier != format.Tier ||
					a.Selected.Spec["duration"] != wishes["duration"] || a.Selected.Spec["fps"] != fps || a.Selected.Spec["audio"] != audio {
					t.Fatalf("%v: %+v, %v", wishes, a, err)
				}
			}
		}
	}
}

func TestVideoUnavailableDefaultsAndDurationsRequireNewChoice(t *testing.T) {
	caps := durationCaps()
	for _, value := range []string{"3", "16", "5.5"} {
		a, err := Assess("video", Spec{"duration": value}, caps)
		if err != nil || a.Selected != nil || !slices.Contains(a.Missing, "duration") {
			t.Fatalf("accepted unsupported duration %s: %+v, %v", value, a, err)
		}
	}
	caps.Resolutions = []string{"low", "high", "720p-portrait"}
	a, err := Assess("video", nil, caps)
	if err != nil || a.Selected != nil || len(a.Defaulted) == 0 {
		t.Fatalf("silently replaced default landscape: %+v, %v", a, err)
	}
	caps.Resolutions = []string{"720p-landscape"}
	caps.Durations = nil
	a, err = Assess("video", nil, caps)
	if err != nil || a.Selected != nil || !slices.Contains(a.Missing, "duration") {
		t.Fatalf("silently replaced five seconds with legacy ten: %+v, %v", a, err)
	}
	a, err = Assess("video", Spec{"duration": "10"}, caps)
	if err != nil || a.Selected == nil || a.Selected.Spec["fps"] != "24.3" || VideoRequestDuration(10, caps) != nil {
		t.Fatalf("lost explicit legacy ten seconds: %+v, %v", a, err)
	}
}
