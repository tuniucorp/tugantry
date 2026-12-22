package niuflux

import (
	"encoding/json"
	"os"
	"strconv"
	"testing"
)

func imageFixture(t *testing.T) Capabilities {
	t.Helper()
	raw, err := os.ReadFile("testdata/image-capabilities.json")
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Kinds map[string]Capabilities `json:"kinds"`
	}
	if err = json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	return wire.Kinds["image"]
}

func TestImagePublishedPresetsAndCount(t *testing.T) {
	caps := imageFixture(t)
	for _, tier := range ImageTiers {
		for _, ratio := range ImageRatios {
			for count := 1; count <= 8; count++ {
				wishes := Spec{"resolution": tier, "ratio": ratio, "count": strconv.Itoa(count)}
				a, err := Assess("image", wishes, caps)
				if err != nil || a.Selected == nil {
					t.Fatalf("%v: %+v %v", wishes, a, err)
				}
				req, size, err := ImageRequestForFormat(*a.Selected, caps)
				if err != nil || size != caps.SizePresets[tier][ratio] || req.Count == nil || *req.Count != count || req.Width != nil || req.AspectRatio != ratio {
					t.Fatalf("wrong request %+v %+v %v", req, size, err)
				}
			}
		}
	}
	a, err := Assess("image", Spec{"resolution": "1.5K", "ratio": "16:9", "count": "4"}, caps)
	if err != nil || a.Selected == nil || a.Selected.Spec["resolution"] != "2048x1152" {
		t.Fatal(a, err)
	}
	for _, spec := range []Spec{{"resolution": "3K"}, {"count": "9"}, {"width": "3072", "height": "3072"}, {"width": "1025", "height": "1024"}, {"width": "512", "height": "2048"}} {
		a, err := Assess("image", spec, caps)
		if err != nil || a.Selected != nil {
			t.Fatalf("accepted unsupported spec %v: %+v %v", spec, a, err)
		}
	}
}

func TestImageCustomAndLegacySelection(t *testing.T) {
	if !(Spec{"width": "1152", "height": "2048"}).Portrait() || !(Spec{"width": "1152", "height": "2048"}).TwoK() {
		t.Fatal("custom wishes missing from explicit dimension telemetry")
	}
	caps := imageFixture(t)
	a, err := Assess("image", Spec{"width": "960", "height": "1280", "ratio": "3:4", "count": "8"}, caps)
	if err != nil || a.Selected == nil || a.Selected.Tier != "custom" {
		t.Fatal(a, err)
	}
	req, size, err := ImageRequestForFormat(*a.Selected, caps)
	if err != nil || size != (ImageSize{960, 1280}) || req.AspectRatio != "" || *req.Width != 960 || *req.Height != 1280 || *req.Count != 8 {
		t.Fatal(req, size, err)
	}
	legacy := Capabilities{Resolutions: []string{"1024", "2048"}}
	a, err = Assess("image", Spec{"resolution": "2k"}, legacy)
	if err != nil || a.Selected == nil {
		t.Fatal(a, err)
	}
	req, size, err = ImageRequestForFormat(*a.Selected, legacy)
	if err != nil || size != (ImageSize{2048, 2048}) || req.Count != nil || req.AspectRatio != "" {
		t.Fatal(req, size, err)
	}
	for _, spec := range []Spec{{"count": "2"}, {"ratio": "9:16"}, {"resolution": "1.5k"}, {"width": "960", "height": "1280"}} {
		a, err = Assess("image", spec, legacy)
		if err != nil || a.Selected != nil {
			t.Fatalf("legacy capability expanded: %v %+v %v", spec, a, err)
		}
	}
	caps.SizePresets["2048"]["16:9"] = ImageSize{2048, 2048}
	if _, err = ValidateImage(ImageRequest{Resolution: "2048", AspectRatio: "16:9"}, caps); err == nil {
		t.Fatal("accepted contradictory aspect metadata")
	}
}
