package niuflux

import (
	"slices"
	"testing"
)

func TestAssessActualFormatAndMissingWishes(t *testing.T) {
	for _, tc := range []struct {
		kind     string
		wishes   Spec
		tiers    []string
		selected string
		missing  []string
	}{
		{"image", nil, []string{"1024", "2048"}, "1024", nil},
		{"image", Spec{"resolution": "2K"}, []string{"1024", "2048"}, "2048", nil},
		{"image", Spec{"resolution": "2048×2048"}, []string{"2048"}, "2048", nil},
		{"image", Spec{"resolution": "2K"}, []string{"1024"}, "", []string{"resolution"}},
		{"video", Spec{"ratio": "32:18", "resolution": "high", "duration": "10.0", "fps": "24.30"}, []string{"low", "high"}, "high", nil},
		{"video", Spec{"ratio": "9:5", "resolution": "low", "duration": "10"}, []string{"high", "low"}, "low", nil},
		{"video", Spec{"ratio": "16:9", "resolution": "low", "duration": "10"}, []string{"low", "high"}, "", []string{"combination"}},
		{"video", Spec{"orientation": "portrait", "resolution": "2K", "ratio": "9:16", "duration": "15", "fps": "30", "audio": "true", "count": "2", "reference": "true"}, []string{"high", "low"}, "", []string{"audio", "count", "duration", "fps", "orientation", "ratio", "reference", "resolution"}},
	} {
		a, err := Assess(tc.kind, tc.wishes, Capabilities{Resolutions: tc.tiers})
		if err != nil {
			t.Fatal(err)
		}
		var got string
		if a.Selected != nil {
			got = a.Selected.Tier
		}
		if got != tc.selected || !slices.Equal(a.Missing, tc.missing) {
			t.Errorf("%v: selected %q missing %v", tc.wishes, got, a.Missing)
		}
	}
	for _, spec := range []Spec{{"url": "https://example.invalid"}, {"orientation": "private text"}, {"duration": "10 seconds"}, {"audio": "arbitrary"}} {
		if _, err := Normalize(spec); err == nil {
			t.Error("accepted unbounded fields")
		}
	}
	for _, spec := range []Spec{{"orientation": "portrait", "resolution": "2k"}, {"ratio": "9:16", "resolution": "2048"}, {"resolution": "1152x2048"}} {
		if !spec.Portrait() || !spec.TwoK() {
			t.Errorf("missed explicit demand: %v", spec)
		}
	}
	if (Spec{}).Portrait() || (Spec{}).TwoK() {
		t.Fatal("counted defaults as wishes")
	}
}

func TestAssessAudioAndReviewedPortrait(t *testing.T) {
	caps := Capabilities{Resolutions: []string{"low", "high", "720p-landscape", "720p-portrait", "1080p-portrait"}, Audio: true, DefaultAudio: true, Durations: []int{4, 5, 10, 15}}
	for _, tc := range []struct {
		name, tier, audio string
		wishes            Spec
		missing           []string
	}{
		{"default sound", "720p-landscape", "true", nil, nil},
		{"explicit silence", "720p-landscape", "false", Spec{"audio": "false"}, nil},
		{"portrait 720p", "720p-portrait", "true", Spec{"resolution": "720P", "orientation": "portrait", "ratio": "9:16"}, nil},
		{"portrait pixels", "720p-portrait", "false", Spec{"resolution": "720x1280", "audio": "false"}, nil},
		{"portrait tier", "720p-portrait", "true", Spec{"resolution": "720p-portrait"}, nil},
		{"portrait short side", "", "", Spec{"resolution": "1280p"}, []string{"resolution"}},
		{"landscape 720p", "720p-landscape", "true", Spec{"resolution": "720p", "orientation": "landscape"}, nil},
		{"unsupported duration", "", "", Spec{"resolution": "720p", "duration": "16"}, []string{"duration"}},
		{"unsupported 2K", "", "", Spec{"orientation": "portrait", "resolution": "2K"}, []string{"resolution"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, err := Assess("video", tc.wishes, caps)
			if err != nil || !slices.Equal(a.Missing, tc.missing) {
				t.Fatalf("assessment: %+v, %v", a, err)
			}
			if tc.tier == "" {
				if a.Selected != nil {
					t.Fatal("unsupported wishes produced a generation format")
				}
				return
			}
			if a.Selected == nil || a.Selected.Tier != tc.tier || a.Selected.Spec["audio"] != tc.audio {
				t.Fatalf("wrong selected format: %+v", a.Selected)
			}
			if _, given := tc.wishes["audio"]; !given {
				if _, counted := a.Requested["audio"]; counted {
					t.Fatal("default audio became an explicit employee requirement")
				}
			}
		})
	}
	a, err := Assess("video", nil, caps)
	if err != nil || a.Selected == nil || a.Selected.Spec["audio"] != "true" {
		t.Fatal("audio choice leaked into another request")
	}
	caps.DefaultAudio = false
	a, err = Assess("video", nil, caps)
	if err != nil || a.Selected == nil || a.Selected.Spec["audio"] != "false" {
		t.Fatal("ignored the declared upstream default")
	}
	caps.Audio = false
	a, err = Assess("video", Spec{"audio": "true"}, caps)
	if err != nil || a.Selected != nil || !slices.Equal(a.Missing, []string{"audio"}) {
		t.Fatal("accepted sound from a service without audio capability")
	}
	caps.Resolutions = []string{"1080p-portrait"}
	if _, err = Assess("video", nil, caps); err != ErrNoFormat {
		t.Fatal("advertising an unreviewed tier enabled it")
	}
}

func TestAssessSixRatiosBothQualitiesAndAliases(t *testing.T) {
	for _, tc := range []struct{ tier, pixels, ratio, orientation string }{
		{"480p-21x9", "1120x480", "21:9", "landscape"},
		{"720p-21x9", "1680x720", "21:9", "landscape"},
		{"480p-landscape", "854x480", "16:9", "landscape"},
		{"720p-landscape", "1280x720", "16:9", "landscape"},
		{"480p-4x3", "640x480", "4:3", "landscape"},
		{"720p-4x3", "960x720", "4:3", "landscape"},
		{"480p-1x1", "480x480", "1:1", "square"},
		{"720p-1x1", "720x720", "1:1", "square"},
		{"480p-3x4", "480x640", "3:4", "portrait"},
		{"720p-3x4", "720x960", "3:4", "portrait"},
		{"480p-portrait", "480x854", "9:16", "portrait"},
		{"720p-portrait", "720x1280", "9:16", "portrait"},
	} {
		t.Run(tc.tier, func(t *testing.T) {
			quality := tc.tier[:4]
			caps := Capabilities{Resolutions: []string{tc.tier, "unreviewed-size"}, Audio: true, DefaultAudio: true, Durations: []int{4, 5, 10, 15}}
			for _, wishes := range []Spec{{"resolution": tc.tier}, {"resolution": tc.pixels}, {"resolution": quality, "ratio": tc.ratio, "orientation": tc.orientation}} {
				a, err := Assess("video", wishes, caps)
				if err != nil || a.Selected == nil || a.Selected.Tier != tc.tier || a.Selected.Spec["resolution"] != tc.pixels || a.Selected.Spec["audio"] != "true" {
					t.Fatalf("wrong format for %v: %+v, %v", wishes, a, err)
				}
			}
			caps.Resolutions = []string{"low"}
			a, err := Assess("video", Spec{"resolution": tc.tier}, caps)
			if err != nil || a.Selected != nil || !slices.Contains(a.Missing, "resolution") {
				t.Fatalf("enabled an unavailable tier: %+v, %v", a, err)
			}
		})
	}
	for _, resolution := range []string{"480p-2x1", "1080p-21x9", "720p-21x9/private"} {
		if _, err := Normalize(Spec{"resolution": resolution}); err == nil {
			t.Fatalf("accepted unreviewed tier %q", resolution)
		}
	}
}
