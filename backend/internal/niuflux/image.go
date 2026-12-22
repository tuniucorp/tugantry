package niuflux

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
)

var ImageRatios = []string{"1:1", "3:4", "16:9", "4:3", "9:16", "2:3", "3:2", "21:9"}
var ImageTiers = []string{"1024", "1536", "2048"}

type ImageSize struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

type ImageLimits struct {
	MinSide        int `json:"min_side"`
	MaxSide        int `json:"max_side"`
	MultipleOf     int `json:"multiple_of"`
	MaxPixels      int `json:"max_pixels"`
	MaxAspectRatio int `json:"max_aspect_ratio"`
}

type ImageCapabilities struct {
	Counts        []int                           `json:"counts"`
	DefaultCount  int                             `json:"default_count"`
	AspectRatios  []string                        `json:"aspect_ratios"`
	SizePresets   map[string]map[string]ImageSize `json:"size_presets"`
	CustomSize    *ImageLimits                    `json:"custom_size"`
	ResultFormats struct {
		Single   string `json:"single"`
		Multiple string `json:"multiple"`
	} `json:"result_formats"`
}

// Pointer fields preserve omission for old services and already confirmed jobs.
type ImageRequest struct {
	Resolution  string `json:"resolution"`
	Count       *int   `json:"count,omitempty"`
	AspectRatio string `json:"aspect_ratio,omitempty"`
	Width       *int   `json:"width,omitempty"`
	Height      *int   `json:"height,omitempty"`
}

func ValidImageSize(size ImageSize) bool {
	w, h := size.Width, size.Height
	return w >= 256 && h >= 256 && w <= 4096 && h <= 4096 && w%32 == 0 && h%32 == 0 && w*h <= 2048*2048 && max(w, h) <= 3*min(w, h)
}

func imageCount(caps Capabilities, count int) bool {
	if count < 1 || count > 8 {
		return false
	}
	if len(caps.Counts) == 0 {
		return count == 1
	}
	return slices.Contains(caps.Counts, count) && (count == 1 || caps.ResultFormats.Multiple == "application/zip")
}

// ValidateImage intersects published capabilities with the reviewed 2K policy.
func ValidateImage(req ImageRequest, caps Capabilities) (ImageSize, error) {
	bad := errors.New("invalid or unavailable image specification")
	if !slices.Contains(caps.Resolutions, req.Resolution) {
		return ImageSize{}, bad
	}
	count := 1
	if req.Count != nil {
		count = *req.Count
		if len(caps.Counts) == 0 {
			return ImageSize{}, bad
		}
	}
	if !imageCount(caps, count) {
		return ImageSize{}, bad
	}
	if req.Resolution == "custom" {
		limits := caps.CustomSize
		if req.Width == nil || req.Height == nil || req.AspectRatio != "" || limits == nil || limits.MultipleOf != 32 || limits.MinSide < 1 || limits.MaxSide < limits.MinSide || limits.MaxPixels < 1 || limits.MaxAspectRatio < 1 {
			return ImageSize{}, bad
		}
		size := ImageSize{*req.Width, *req.Height}
		if !ValidImageSize(size) || min(size.Width, size.Height) < limits.MinSide || max(size.Width, size.Height) > limits.MaxSide || size.Width*size.Height > limits.MaxPixels || max(size.Width, size.Height) > min(3, limits.MaxAspectRatio)*min(size.Width, size.Height) {
			return ImageSize{}, bad
		}
		return size, nil
	}
	if !slices.Contains(ImageTiers, req.Resolution) || req.Width != nil || req.Height != nil {
		return ImageSize{}, bad
	}
	ratio := req.AspectRatio
	if ratio == "" {
		ratio = "1:1"
	}
	if !slices.Contains(ImageRatios, ratio) {
		return ImageSize{}, bad
	}
	var size ImageSize
	if len(caps.SizePresets) > 0 {
		if !slices.Contains(caps.AspectRatios, ratio) {
			return ImageSize{}, bad
		}
		size = caps.SizePresets[req.Resolution][ratio]
	} else {
		if req.AspectRatio != "" || req.Resolution == "1536" {
			return ImageSize{}, bad
		}
		edge, _ := strconv.Atoi(req.Resolution)
		size = ImageSize{edge, edge}
	}
	edge, _ := strconv.Atoi(req.Resolution)
	if !ValidImageSize(size) || size.Width*size.Height > edge*edge {
		return ImageSize{}, bad
	}
	var x, y int
	fmt.Sscanf(ratio, "%d:%d", &x, &y)
	difference := size.Width*y - size.Height*x
	if difference < 0 {
		difference = -difference
	}
	if difference*100 > 4*size.Height*x {
		return ImageSize{}, bad
	}
	return size, nil
}

func imageFormat(req ImageRequest, caps Capabilities) (Format, error) {
	size, err := ValidateImage(req, caps)
	if err != nil {
		return Format{}, err
	}
	count := 1
	if req.Count != nil {
		count = *req.Count
	}
	ratio := req.AspectRatio
	if ratio == "" {
		if req.Resolution == "custom" {
			a, b := size.Width, size.Height
			for b != 0 {
				a, b = b, a%b
			}
			ratio = fmt.Sprintf("%d:%d", size.Width/a, size.Height/a)
		} else {
			ratio = "1:1"
		}
	}
	orientation := "square"
	if size.Width > size.Height {
		orientation = "landscape"
	} else if size.Width < size.Height {
		orientation = "portrait"
	}
	return Format{req.Resolution, Spec{"resolution": fmt.Sprintf("%dx%d", size.Width, size.Height), "ratio": ratio, "orientation": orientation, "count": strconv.Itoa(count), "reference": "false", "width": strconv.Itoa(size.Width), "height": strconv.Itoa(size.Height)}}, nil
}

// ImageRequestForFormat builds only fields the upstream explicitly understands.
func ImageRequestForFormat(format Format, caps Capabilities) (ImageRequest, ImageSize, error) {
	req := ImageRequest{Resolution: format.Tier}
	count, _ := strconv.Atoi(format.Spec["count"])
	if len(caps.Counts) > 0 {
		req.Count = &count
	}
	if format.Tier == "custom" {
		w, _ := strconv.Atoi(format.Spec["width"])
		h, _ := strconv.Atoi(format.Spec["height"])
		req.Width, req.Height = &w, &h
	} else if len(caps.SizePresets) > 0 {
		req.AspectRatio = format.Spec["ratio"]
	}
	size, err := ValidateImage(req, caps)
	return req, size, err
}

func imageFormats(wishes Spec, caps Capabilities) []Format {
	count := caps.DefaultCount
	if !imageCount(caps, count) {
		count = 1
	}
	if requested, err := strconv.Atoi(wishes["count"]); err == nil && imageCount(caps, requested) {
		count = requested
	}
	var out []Format
	for _, tier := range ImageTiers {
		ratios := []string{""}
		if len(caps.SizePresets) > 0 {
			ratios = ImageRatios
		}
		for _, ratio := range ratios {
			req := ImageRequest{Resolution: tier, AspectRatio: ratio}
			if len(caps.Counts) > 0 {
				req.Count = &count
			}
			if format, err := imageFormat(req, caps); err == nil {
				out = append(out, format)
			}
		}
	}
	w, _ := strconv.Atoi(wishes["width"])
	h, _ := strconv.Atoi(wishes["height"])
	if w == 0 && h == 0 {
		fmt.Sscanf(wishes["resolution"], "%dx%d", &w, &h)
	}
	if w > 0 && h > 0 {
		req := ImageRequest{Resolution: "custom", Width: &w, Height: &h}
		if len(caps.Counts) > 0 {
			req.Count = &count
		}
		if format, err := imageFormat(req, caps); err == nil {
			out = append(out, format)
		}
	}
	return out
}
