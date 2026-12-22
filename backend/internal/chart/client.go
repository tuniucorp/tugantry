package chart

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"tugantry/backend/internal/workerhttp"
)

const (
	MaxRequestBytes = 2 * 1024 * 1024
	MaxOutputBytes  = 10 * 1024 * 1024
)

var ErrBusy = errors.New("chart worker busy")

type Result struct {
	Format        string          `json:"format"`
	MIMEType      string          `json:"mimeType"`
	Width         int             `json:"width"`
	Height        int             `json:"height"`
	Data          string          `json:"data"`
	EChartsOption json.RawMessage `json:"echartsOption,omitempty"`
	Warnings      []string        `json:"warnings,omitempty"`
}

type Client struct {
	http *workerhttp.Client
}

func NewClient(url, token string, timeout time.Duration) *Client {
	return &Client{http: workerhttp.New(url, token, timeout)}
}

func (c *Client) Enabled() bool { return c != nil && c.http.Enabled() }

func (c *Client) Render(ctx context.Context, request []byte) (Result, error) {
	if c == nil {
		return Result{}, fmt.Errorf("chart worker unavailable")
	}
	body, err := c.http.Post(ctx, workerhttp.PostOptions{
		Path:           "/v1/render",
		ContentType:    "application/json",
		Body:           request,
		MaxOutputBytes: MaxOutputBytes,
		WorkerName:     "chart worker",
		ErrBusy:        ErrBusy,
	})
	if err != nil {
		return Result{}, err
	}
	var result Result
	if json.Unmarshal(body, &result) != nil || result.Data == "" || result.Width < 1 || result.Height < 1 {
		return Result{}, fmt.Errorf("invalid chart worker response")
	}
	return result, nil
}
