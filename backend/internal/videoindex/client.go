package videoindex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const maxResultBytes = 8 << 20

var ErrNotAuthorized = errors.New("ark_not_authorized")

type Segment struct {
	StartMS         int64     `json:"startMs"`
	EndMS           int64     `json:"endMs"`
	Title           string    `json:"title"`
	Summary         string    `json:"summary"`
	Transcript      string    `json:"transcript,omitempty"`
	OCRText         string    `json:"ocrText,omitempty"`
	Labels          []string  `json:"labels"`
	VisualEmbedding []float64 `json:"visualEmbedding"`
	TextEmbedding   []float64 `json:"textEmbedding"`
	Confidence      float64   `json:"confidence"`
	SemanticGroup   string    `json:"semanticGroup,omitempty"`
}

type Result struct {
	DurationMS int64     `json:"durationMs"`
	Width      int       `json:"width"`
	Height     int       `json:"height"`
	Segments   []Segment `json:"segments"`
}

type ImageResult struct {
	Width           int       `json:"width"`
	Height          int       `json:"height"`
	Title           string    `json:"title"`
	Summary         string    `json:"summary"`
	OCRText         string    `json:"ocrText"`
	Labels          []string  `json:"labels"`
	VisualEmbedding []float64 `json:"visualEmbedding"`
	TextEmbedding   []float64 `json:"textEmbedding"`
	Confidence      float64   `json:"confidence"`
	SemanticGroup   string    `json:"semanticGroup"`
}

type Analyzer interface {
	Analyze(context.Context, io.Reader, int64, string, string) (Result, error)
	Embed(context.Context, string) ([]float64, error)
}

type ImageAnalyzer interface {
	AnalyzeImage(context.Context, io.Reader, int64, string, string) (ImageResult, error)
	Embed(context.Context, string) ([]float64, error)
}

type arkKeyContextKey struct{}

// WithArkAPIKey attaches a Backend-resolved Volc Ark API key to ctx.
func WithArkAPIKey(ctx context.Context, apiKey string) context.Context {
	return context.WithValue(ctx, arkKeyContextKey{}, strings.TrimSpace(apiKey))
}

func arkAPIKeyFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	value, _ := ctx.Value(arkKeyContextKey{}).(string)
	return strings.TrimSpace(value)
}

func (c *Client) Embed(ctx context.Context, text string) ([]float64, error) {
	if c.url == "" || c.token == "" || strings.TrimSpace(text) == "" || len(text) > 4096 {
		return nil, errors.New("video search embedding unavailable")
	}
	body, _ := json.Marshal(map[string]string{"text": strings.TrimSpace(text)})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url+"/v1/embed", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	if key := arkAPIKeyFromContext(ctx); key != "" {
		req.Header.Set("X-Video-Ark-Api-Key", key)
	}
	response, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusForbidden {
		return nil, ErrNotAuthorized
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("video embedding worker returned %d", response.StatusCode)
	}
	var output struct {
		Embedding []float64 `json:"embedding"`
	}
	body, err = io.ReadAll(io.LimitReader(response.Body, (256<<10)+1))
	if err != nil || len(body) > 256<<10 || decodeStrict(body, &output) != nil || !validVector(output.Embedding) {
		return nil, errors.New("invalid video search embedding")
	}
	return output.Embedding, nil
}

type Client struct {
	url, token string
	http       *http.Client
}

func New(url, token string, timeout time.Duration) *Client {
	return &Client{url: strings.TrimRight(strings.TrimSpace(url), "/"), token: token, http: &http.Client{Timeout: timeout}}
}

func (c *Client) Analyze(ctx context.Context, input io.Reader, size int64, mimeType, filename string) (Result, error) {
	var result Result
	if c.url == "" || c.token == "" {
		return result, errors.New("video index worker unavailable")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url+"/v1/analyze", input)
	if err != nil {
		return result, err
	}
	req.ContentLength = size
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", mimeType)
	req.Header.Set("X-TuGantry-Filename", filename)
	if key := arkAPIKeyFromContext(ctx); key != "" {
		req.Header.Set("X-Video-Ark-Api-Key", key)
	}
	response, err := c.http.Do(req)
	if err != nil {
		return result, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResultBytes+1))
	if err != nil {
		return result, err
	}
	if len(body) > maxResultBytes {
		return result, errors.New("video index result too large")
	}
	if response.StatusCode == http.StatusForbidden {
		return result, ErrNotAuthorized
	}
	if response.StatusCode != http.StatusOK {
		return result, fmt.Errorf("video index worker returned %d", response.StatusCode)
	}
	if err = decodeStrict(body, &result); err != nil {
		return Result{}, fmt.Errorf("decode video index result: %w", err)
	}
	if err = Validate(&result); err != nil {
		return Result{}, err
	}
	return result, nil
}

func (c *Client) AnalyzeImage(ctx context.Context, input io.Reader, size int64, mimeType, filename string) (ImageResult, error) {
	var result ImageResult
	if c.url == "" || c.token == "" {
		return result, errors.New("image index worker unavailable")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url+"/v1/images/analyze", input)
	if err != nil {
		return result, err
	}
	req.ContentLength = size
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", mimeType)
	req.Header.Set("X-TuGantry-Filename", filename)
	if key := arkAPIKeyFromContext(ctx); key != "" {
		req.Header.Set("X-Video-Ark-Api-Key", key)
	}
	response, err := c.http.Do(req)
	if err != nil {
		return result, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResultBytes+1))
	if err != nil {
		return result, err
	}
	if len(body) > maxResultBytes {
		return result, errors.New("image index result too large")
	}
	if response.StatusCode == http.StatusForbidden {
		return result, ErrNotAuthorized
	}
	if response.StatusCode != http.StatusOK {
		return result, fmt.Errorf("image index worker returned %d", response.StatusCode)
	}
	if err = decodeStrict(body, &result); err != nil {
		return ImageResult{}, fmt.Errorf("decode image index result: %w", err)
	}
	if result.Width < 1 || result.Height < 1 || strings.TrimSpace(result.Summary) == "" || len(result.Labels) > 8 || !validVector(result.VisualEmbedding) || !validVector(result.TextEmbedding) || result.Confidence < 0 || result.Confidence > 1 {
		return ImageResult{}, errors.New("invalid image index result")
	}
	return result, nil
}

func (c *Client) WorkerStatus(ctx context.Context) (envConfigured bool, reachable bool) {
	if c == nil || c.url == "" || c.token == "" {
		return false, false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url+"/v1/status", nil)
	if err != nil {
		return false, false
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return false, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, false
	}
	var status struct {
		EnvConfigured bool `json:"envConfigured"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&status)
	return status.EnvConfigured, true
}

func decodeStrict(body []byte, output any) error {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(output); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("unexpected trailing JSON")
	}
	return nil
}
