package media

import (
	"context"
	"errors"
	"time"

	"tugantry/backend/internal/workerhttp"
)

const MaxBytes = 32 * 1024 * 1024

var ErrBusy = errors.New("media worker busy")

type Client struct {
	worker *workerhttp.Client
}

type Request struct {
	Operation       string
	InputExtension  string
	OutputExtension string
	Options         string
	Input           []byte
}

type Result struct {
	ContentType string
	Body        []byte
}

func NewClient(url, token string, timeout time.Duration) *Client {
	return &Client{
		worker: workerhttp.New(url, token, timeout),
	}
}

func (c *Client) Enabled() bool { return c != nil && c.worker.Enabled() }

func (c *Client) Process(ctx context.Context, input Request) (Result, error) {
	body, contentType, err := c.worker.PostRaw(ctx, workerhttp.PostOptions{
		Path:        "/v1/process",
		ContentType: "application/octet-stream",
		Headers: map[string]string{
			"X-TuGantry-Media-Operation":  input.Operation,
			"X-TuGantry-Input-Extension":  input.InputExtension,
			"X-TuGantry-Output-Extension": input.OutputExtension,
			"X-TuGantry-Media-Options":    input.Options,
		},
		Body:           input.Input,
		MaxOutputBytes: MaxBytes,
		WorkerName:     "media worker",
		ErrBusy:        ErrBusy,
	})
	if err != nil {
		return Result{}, err
	}
	return Result{ContentType: contentType, Body: body}, nil
}
