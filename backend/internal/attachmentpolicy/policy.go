// Package attachmentpolicy owns the versioned composer contract shared with Runtime.
package attachmentpolicy

import (
	_ "embed"
	"encoding/json"
)

//go:embed policy.json
var source []byte

type Policy struct {
	Version           int   `json:"version"`
	MaxCount          int   `json:"maxCount"`
	DocumentBytes     int64 `json:"documentBytes"`
	ImageBytes        int64 `json:"imageBytes"`
	TotalBytes        int64 `json:"totalBytes"`
	ImageTotalBytes   int64 `json:"imageTotalBytes"`
	ImagePixels       int64 `json:"imagePixels"`
	ImageDimension    int   `json:"imageDimension"`
	UploadConcurrency int   `json:"uploadConcurrency"`
}

var catalog struct {
	ReleaseVersion int      `json:"releaseVersion"`
	Versions       []Policy `json:"versions"`
	Extensions     []string `json:"extensions"`
}

func init() {
	if err := json.Unmarshal(source, &catalog); err != nil {
		panic(err)
	}
}
func ForVersion(version int) (Policy, bool) {
	for _, p := range catalog.Versions {
		if p.Version == version {
			return p, true
		}
	}
	return Policy{}, false
}
func Legacy() Policy       { p, _ := ForVersion(1); return p }
func Current() Policy      { p, _ := ForVersion(catalog.ReleaseVersion); return p }
func Extensions() []string { return append([]string(nil), catalog.Extensions...) }

func MaxDocumentBytes() int64 {
	var maxBytes int64
	for _, p := range catalog.Versions {
		if p.DocumentBytes > maxBytes {
			maxBytes = p.DocumentBytes
		}
	}
	return maxBytes
}

func MaxImageBytes() int64 {
	var maxBytes int64
	for _, p := range catalog.Versions {
		if p.ImageBytes > maxBytes {
			maxBytes = p.ImageBytes
		}
	}
	return maxBytes
}

func MaxCount() int {
	var maxCount int
	for _, p := range catalog.Versions {
		if p.MaxCount > maxCount {
			maxCount = p.MaxCount
		}
	}
	return maxCount
}

func MaxImagePixels() int64 {
	var maxPixels int64
	for _, p := range catalog.Versions {
		if p.ImagePixels > maxPixels {
			maxPixels = p.ImagePixels
		}
	}
	return maxPixels
}

func MaxImageDimension() int {
	var maxDim int
	for _, p := range catalog.Versions {
		if p.ImageDimension > maxDim {
			maxDim = p.ImageDimension
		}
	}
	return maxDim
}

const RequestBytes int64 = 51 * 1024 * 1024

type File struct {
	Size           int64
	Image          bool
	ExpandedFormat bool
}

// Validate uses canonical stored sizes; the legacy path keeps its pre-existing
// per-file/count rules and never makes old requests depend on discovery.
func Validate(files []File, p Policy) string {
	if len(files) > p.MaxCount {
		return "attachment_count_exceeded"
	}
	var total, images int64
	for _, f := range files {
		limit := p.DocumentBytes
		if f.Image {
			limit = p.ImageBytes
			images += f.Size
		}
		if f.Size <= 0 {
			return "attachment_empty"
		}
		if f.Size > limit {
			return "attachment_too_large"
		}
		if f.ExpandedFormat && p.Version < 2 {
			return "attachment_policy_unconfirmed"
		}
		total += f.Size
	}
	if total > p.TotalBytes {
		return "attachment_total_exceeded"
	}
	if images > p.ImageTotalBytes {
		return "attachment_images_total_exceeded"
	}
	return ""
}
