package asr

import (
	"context"
	"io"
)

type FileSegment struct {
	StartMS   int64  `json:"startMs"`
	EndMS     int64  `json:"endMs"`
	Text      string `json:"text"`
	SpeakerID int    `json:"speakerId,omitempty"`
}

type FileResult struct {
	Text       string        `json:"text"`
	DurationMS int64         `json:"durationMs"`
	Segments   []FileSegment `json:"segments"`
}

type FileProvider interface {
	Recognize(context.Context, io.Reader, int64, string) (FileResult, error)
}
