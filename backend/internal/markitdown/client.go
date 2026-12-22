package markitdown

import (
	"context"
	"errors"
	"fmt"
	"time"

	"tugantry/backend/internal/workerhttp"
)

const (
	MaxInputBytes  = 100 * 1024 * 1024
	MaxOutputBytes = 16 * 1024 * 1024
)

var ErrBusy = errors.New("markitdown worker busy")

type Client struct {
	http *workerhttp.Client
}

func NewClient(url, token string, timeout time.Duration) *Client {
	return &Client{http: workerhttp.New(url, token, timeout)}
}

func (c *Client) Enabled() bool { return c != nil && c.http.Enabled() }

func (c *Client) Convert(ctx context.Context, extension string, input []byte) ([]byte, error) {
	if c == nil {
		return nil, fmt.Errorf("markitdown worker unavailable")
	}
	return c.http.Post(ctx, workerhttp.PostOptions{
		Path:           "/v1/convert",
		ContentType:    "application/octet-stream",
		Headers:        map[string]string{"X-TuGantry-Input-Extension": extension},
		Body:           input,
		MaxOutputBytes: MaxOutputBytes,
		WorkerName:     "markitdown worker",
		ErrBusy:        ErrBusy,
	})
}
