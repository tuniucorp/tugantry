package niuflux

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"tugantry/backend/internal/integration"
)

// Version binds confirmations and telemetry to the reviewed chat contract.
const Version = "niuflux-chat-v4"

var ErrNoFormat = errors.New("no enabled generation format")

type Spec map[string]string

type Capabilities struct {
	Resolutions     []string `json:"resolutions"`
	Audio           bool     `json:"audio"`
	DefaultAudio    bool     `json:"default_audio"`
	Durations       []int    `json:"durations,omitempty"`
	DefaultDuration *int     `json:"default_duration,omitempty"`
	ImageCapabilities
}

type Format struct {
	Tier string `json:"tier"`
	Spec Spec   `json:"spec"`
}

var formats = map[string][]Format{
	"image": {
		{"1024", Spec{"resolution": "1024x1024", "ratio": "1:1", "orientation": "square", "count": "1", "reference": "false"}},
		{"2048", Spec{"resolution": "2048x2048", "ratio": "1:1", "orientation": "square", "count": "1", "reference": "false"}},
	},
	"video": {
		{"low", Spec{"resolution": "576x320", "ratio": "9:5", "orientation": "landscape", "duration": "10", "fps": "24.3", "audio": "false", "count": "1", "reference": "false"}},
		{"high", Spec{"resolution": "1024x576", "ratio": "16:9", "orientation": "landscape", "duration": "10", "fps": "24.3", "audio": "false", "count": "1", "reference": "false"}},
		{"720p-portrait", Spec{"resolution": "720x1280", "ratio": "9:16", "orientation": "portrait", "duration": "10", "fps": "24.3", "audio": "false", "count": "1", "reference": "false"}},
		{"480p-21x9", Spec{"resolution": "1120x480", "ratio": "21:9", "orientation": "landscape", "duration": "10", "fps": "24.3", "audio": "false", "count": "1", "reference": "false"}},
		{"720p-21x9", Spec{"resolution": "1680x720", "ratio": "21:9", "orientation": "landscape", "duration": "10", "fps": "24.3", "audio": "false", "count": "1", "reference": "false"}},
		{"480p-landscape", Spec{"resolution": "854x480", "ratio": "16:9", "orientation": "landscape", "duration": "10", "fps": "24.3", "audio": "false", "count": "1", "reference": "false"}},
		{"720p-landscape", Spec{"resolution": "1280x720", "ratio": "16:9", "orientation": "landscape", "duration": "10", "fps": "24.3", "audio": "false", "count": "1", "reference": "false"}},
		{"480p-4x3", Spec{"resolution": "640x480", "ratio": "4:3", "orientation": "landscape", "duration": "10", "fps": "24.3", "audio": "false", "count": "1", "reference": "false"}},
		{"720p-4x3", Spec{"resolution": "960x720", "ratio": "4:3", "orientation": "landscape", "duration": "10", "fps": "24.3", "audio": "false", "count": "1", "reference": "false"}},
		{"480p-1x1", Spec{"resolution": "480x480", "ratio": "1:1", "orientation": "square", "duration": "10", "fps": "24.3", "audio": "false", "count": "1", "reference": "false"}},
		{"720p-1x1", Spec{"resolution": "720x720", "ratio": "1:1", "orientation": "square", "duration": "10", "fps": "24.3", "audio": "false", "count": "1", "reference": "false"}},
		{"480p-3x4", Spec{"resolution": "480x640", "ratio": "3:4", "orientation": "portrait", "duration": "10", "fps": "24.3", "audio": "false", "count": "1", "reference": "false"}},
		{"720p-3x4", Spec{"resolution": "720x960", "ratio": "3:4", "orientation": "portrait", "duration": "10", "fps": "24.3", "audio": "false", "count": "1", "reference": "false"}},
		{"480p-portrait", Spec{"resolution": "480x854", "ratio": "9:16", "orientation": "portrait", "duration": "10", "fps": "24.3", "audio": "false", "count": "1", "reference": "false"}},
	},
}

var fields = map[string]*regexp.Regexp{
	"resolution":  regexp.MustCompile(`^(custom|low|high|(480|720)p-(landscape|portrait|21x9|4x3|1x1|3x4)|[1-9][0-9]?(\.5)?[kK]|[1-9][0-9]{0,4}([pP]|x[1-9][0-9]{0,4})?)$`),
	"width":       regexp.MustCompile(`^[1-9][0-9]{0,4}$`),
	"height":      regexp.MustCompile(`^[1-9][0-9]{0,4}$`),
	"ratio":       regexp.MustCompile(`^[1-9][0-9]{0,3}:[1-9][0-9]{0,3}$`),
	"orientation": regexp.MustCompile(`^(portrait|landscape|square)$`),
	"duration":    regexp.MustCompile(`^[1-9][0-9]{0,4}(\.[0-9]{1,2})?$`),
	"fps":         regexp.MustCompile(`^[1-9][0-9]{0,2}(\.[0-9]{1,3})?$`),
	"count":       regexp.MustCompile(`^[1-9][0-9]{0,3}$`),
	"audio":       regexp.MustCompile(`^(true|false)$`),
	"reference":   regexp.MustCompile(`^(true|false)$`),
}

type Assessment struct {
	Requested Spec     `json:"requested"`
	Defaulted Spec     `json:"defaulted,omitempty"`
	Missing   []string `json:"missing"`
	Options   []Format `json:"options"`
	Selected  *Format  `json:"selected,omitempty"`
}

// Normalize returns only structured, bounded values suitable for telemetry.
func Normalize(wishes Spec) (Spec, error) {
	requested := Spec{}
	for key, value := range wishes {
		if key == "resolution" {
			value = strings.ReplaceAll(strings.ToLower(value), "×", "x")
		}
		pattern, ok := fields[key]
		if !ok || !pattern.MatchString(value) {
			return nil, errors.New("invalid specification")
		}
		if key == "duration" || key == "fps" {
			number, _ := strconv.ParseFloat(value, 64)
			value = strconv.FormatFloat(number, 'f', -1, 64)
		}
		requested[key] = strings.ToLower(value)
	}
	return requested, nil
}

// Assess accepts typed wishes beyond today's engine formats. Free text never enters telemetry.
func Assess(kind string, wishes Spec, caps Capabilities) (Assessment, error) {
	a := Assessment{Requested: Spec{}, Missing: []string{}}
	if len(formats[kind]) == 0 {
		return a, errors.New("invalid media kind")
	}
	normalized, err := Normalize(wishes)
	if err != nil {
		return a, err
	}
	a.Requested = normalized
	selection := a.Requested
	available := formats[kind]
	if kind == "image" {
		available = imageFormats(a.Requested, caps)
	} else {
		selection, a.Defaulted = videoSelection(a.Requested)
		available, err = videoFormats(selection, caps)
		if err != nil {
			return a, err
		}
	}
	for _, f := range available {
		if slices.Contains(caps.Resolutions, f.Tier) {
			if kind == "video" {
				f.Spec = maps.Clone(f.Spec)
				audio := caps.Audio && caps.DefaultAudio
				if requested, explicit := a.Requested["audio"]; explicit && caps.Audio {
					audio = requested == "true"
				}
				f.Spec["audio"] = strconv.FormatBool(audio)
			}
			a.Options = append(a.Options, f)
		}
	}
	if len(a.Options) == 0 {
		return a, ErrNoFormat
	}
	for _, f := range a.Options {
		all := true
		for k, v := range selection {
			if !matches(f, k, v) {
				all = false
				break
			}
		}
		if all {
			a.Selected = &f
			return a, nil
		}
	}
	for k, v := range selection {
		if !slices.ContainsFunc(a.Options, func(f Format) bool { return matches(f, k, v) }) {
			a.Missing = append(a.Missing, k)
		}
	}
	if len(a.Missing) == 0 {
		a.Missing = append(a.Missing, "combination")
	}
	sort.Strings(a.Missing)
	return a, nil
}

func matches(f Format, key, value string) bool {
	if key == "resolution" {
		var width, height int
		fmt.Sscanf(f.Spec[key], "%dx%d", &width, &height)
		return value == f.Spec[key] || value == f.Tier || value == strconv.Itoa(min(width, height))+"p" ||
			(value == "1k" && f.Tier == "1024") || (value == "1.5k" && f.Tier == "1536") || (value == "2k" && f.Tier == "2048")
	}
	if key == "ratio" {
		var x, y, a, b int
		fmt.Sscanf(value, "%d:%d", &x, &y)
		fmt.Sscanf(f.Spec[key], "%d:%d", &a, &b)
		return x*b == y*a
	}
	if key == "duration" || key == "fps" {
		target, ok := f.Spec[key]
		if !ok {
			return false
		}
		a, _ := strconv.ParseFloat(target, 64)
		b, _ := strconv.ParseFloat(value, 64)
		return a == b
	}
	return f.Spec[key] == value
}

func Operations() []integration.Operation {
	var ops []integration.Operation
	for _, kind := range []string{"image", "video"} {
		ops = append(ops, integration.Operation{
			Provider:           "niuflux",
			Name:               kind + ".generate",
			Risk:               integration.RiskWrite,
			Transport:          integration.TransportHTTP,
			RequiresCredential: true,
			ProviderAuthorizes: true,
		})
	}
	return ops
}

// Portrait and TwoK describe explicit wishes only, including dimension aliases.
func (spec Spec) Portrait() bool {
	if spec["orientation"] == "portrait" {
		return true
	}
	var w, h int
	if _, err := fmt.Sscanf(spec["ratio"], "%d:%d", &w, &h); err == nil && w < h {
		return true
	}
	_, err := fmt.Sscanf(spec["resolution"], "%dx%d", &w, &h)
	if err != nil {
		w, _ = strconv.Atoi(spec["width"])
		h, _ = strconv.Atoi(spec["height"])
		return w > 0 && h > 0 && w < h
	}
	return err == nil && w < h
}

func (spec Spec) TwoK() bool {
	switch spec["resolution"] {
	case "2k", "2048", "2048x2048":
		return true
	}
	var w, h int
	_, err := fmt.Sscanf(spec["resolution"], "%dx%d", &w, &h)
	if err != nil {
		w, _ = strconv.Atoi(spec["width"])
		h, _ = strconv.Atoi(spec["height"])
		return w > 0 && h > 0 && max(w, h) == 2048
	}
	return err == nil && max(w, h) == 2048
}
