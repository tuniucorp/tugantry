package niuflux

import (
	"errors"
	"maps"
	"slices"
	"strconv"
)

// VideoDurations intersects the service contract with the reviewed integer range.
// A missing list identifies the legacy service whose only duration is ten seconds.
func VideoDurations(caps Capabilities) ([]int, error) {
	if caps.Durations == nil && caps.DefaultDuration == nil {
		return []int{10}, nil
	}
	if len(caps.Durations) == 0 || len(caps.Durations) > 12 {
		return nil, errors.New("invalid video duration capabilities")
	}
	values := slices.Clone(caps.Durations)
	for _, seconds := range values {
		if seconds < 4 || seconds > 15 {
			return nil, errors.New("invalid video duration capabilities")
		}
	}
	slices.Sort(values)
	values = slices.Compact(values)
	if caps.DefaultDuration != nil && !slices.Contains(values, *caps.DefaultDuration) {
		return nil, errors.New("invalid video duration default")
	}
	return values, nil
}

func videoSelection(requested Spec) (Spec, Spec) {
	selection := maps.Clone(requested)
	if selection == nil {
		selection = Spec{}
	}
	defaults := Spec{}
	setDefault := func(key, value string) {
		if _, given := selection[key]; !given {
			selection[key], defaults[key] = value, value
		}
	}
	setDefault("duration", "5")
	setDefault("resolution", "720p")
	// Exact pixels or a complete tier already carry their own aspect ratio.
	if selection["resolution"] == "480p" || selection["resolution"] == "720p" {
		ratio := "16:9"
		switch selection["orientation"] {
		case "portrait":
			ratio = "9:16"
		case "square":
			ratio = "1:1"
		}
		setDefault("ratio", ratio)
	}
	return selection, defaults
}

func videoFormats(selection Spec, caps Capabilities) ([]Format, error) {
	durations, err := VideoDurations(caps)
	if err != nil {
		return nil, err
	}
	seconds, err := strconv.Atoi(selection["duration"])
	if err != nil || !slices.Contains(durations, seconds) {
		seconds = 5
		if !slices.Contains(durations, seconds) {
			seconds = durations[0]
		}
	}
	fps := "24"
	if seconds == 10 {
		fps = "24.3"
	}
	available := make([]Format, 0, len(formats["video"]))
	for _, f := range formats["video"] {
		f.Spec = maps.Clone(f.Spec)
		f.Spec["duration"], f.Spec["fps"] = strconv.Itoa(seconds), fps
		available = append(available, f)
	}
	return available, nil
}

// VideoRequestDuration preserves omission for legacy requests. When the service
// advertises durations, new requests always carry the selected integer explicitly.
func VideoRequestDuration(seconds int, caps Capabilities) *int {
	if caps.Durations == nil {
		return nil
	}
	return &seconds
}
