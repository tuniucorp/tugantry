package videoindex

import (
	"errors"
	"math"
	"strings"
	"unicode/utf8"
)

const (
	maxSegments       = 5000
	maxEmbeddingDims  = 4096
	maxSegmentTextRun = 64 << 10
)

func Validate(result *Result) error {
	if result == nil {
		return errors.New("invalid video index metadata")
	}
	if result.DurationMS <= 0 || result.Width <= 0 || result.Height <= 0 || result.Width > 16384 || result.Height > 16384 || len(result.Segments) == 0 || len(result.Segments) > maxSegments {
		return errors.New("invalid video index metadata")
	}
	var previousEnd int64
	var visualDimensions, textDimensions int
	for index := range result.Segments {
		segment := &result.Segments[index]
		segment.Title = strings.TrimSpace(segment.Title)
		segment.Summary = strings.TrimSpace(segment.Summary)
		segment.Transcript = strings.TrimSpace(segment.Transcript)
		segment.OCRText = strings.TrimSpace(segment.OCRText)
		segment.SemanticGroup = strings.TrimSpace(segment.SemanticGroup)
		if segment.StartMS < previousEnd || segment.EndMS <= segment.StartMS || segment.EndMS > result.DurationMS || segment.Summary == "" || segment.Confidence < 0 || segment.Confidence > 1 {
			return errors.New("invalid video index segment")
		}
		if len(segment.Title)+len(segment.Summary)+len(segment.Transcript)+len(segment.OCRText) > maxSegmentTextRun || !validText(segment.Title, 200) || !validText(segment.Summary, 4000) || !validText(segment.Transcript, maxSegmentTextRun) || !validText(segment.OCRText, maxSegmentTextRun) || !validText(segment.SemanticGroup, 200) {
			return errors.New("video index segment text too large")
		}
		if len(segment.Labels) > 64 || !validVector(segment.VisualEmbedding) || !validVector(segment.TextEmbedding) {
			return errors.New("invalid video index segment features")
		}
		for labelIndex := range segment.Labels {
			segment.Labels[labelIndex] = strings.TrimSpace(segment.Labels[labelIndex])
			if !validText(segment.Labels[labelIndex], 80) || segment.Labels[labelIndex] == "" {
				return errors.New("invalid video index label")
			}
		}
		if index == 0 {
			visualDimensions, textDimensions = len(segment.VisualEmbedding), len(segment.TextEmbedding)
		} else if len(segment.VisualEmbedding) != visualDimensions || len(segment.TextEmbedding) != textDimensions {
			return errors.New("inconsistent video index vector dimensions")
		}
		previousEnd = segment.EndMS
	}
	return nil
}

func validText(value string, maximum int) bool {
	if !utf8.ValidString(value) || len(value) > maximum {
		return false
	}
	for _, char := range value {
		if char < 0x20 && char != '\n' && char != '\t' {
			return false
		}
	}
	return true
}

func validVector(vector []float64) bool {
	if len(vector) == 0 || len(vector) > maxEmbeddingDims {
		return false
	}
	for _, value := range vector {
		if math.IsNaN(value) || math.IsInf(value, 0) || value < -10 || value > 10 {
			return false
		}
	}
	return true
}
