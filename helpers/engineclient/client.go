// Package engineclient calls the internal Python `engine` service (PRD §10.1):
// re-process on stored page lines and the Test endpoint. The api authorizes
// every call first and passes the acting user's id.
package engineclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

type Client struct {
	BaseURL string
	HTTP    *http.Client
}

// FromEnv uses ENGINE_URL (default http://engine:8090).
func FromEnv() *Client {
	base := os.Getenv("ENGINE_URL")
	if base == "" {
		base = "http://engine:8090"
	}
	return &Client{BaseURL: strings.TrimRight(base, "/"), HTTP: &http.Client{Timeout: 30 * time.Minute}}
}

type ReprocessResult struct {
	ID      uint64   `json:"id"`
	Status  string   `json:"status,omitempty"`
	Reasons []string `json:"reasons,omitempty"`
	Skipped string   `json:"skipped,omitempty"`
}

func (c *Client) Reprocess(ctx context.Context, invoiceIDs []uint64, userID uint64) ([]ReprocessResult, error) {
	body, _ := json.Marshal(map[string]interface{}{"invoice_ids": invoiceIDs, "user_id": userID})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/reprocess", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	var out struct {
		Results []ReprocessResult `json:"results"`
	}
	if err := c.do(req, &out); err != nil {
		return nil, err
	}
	return out.Results, nil
}

type TestFile struct {
	Filename string
	Data     []byte
}

// Test forwards sample PDFs; the engine's JSON answer is passed through as is.
func (c *Client) Test(ctx context.Context, hospitalID uint64, hasWatermark bool, files []TestFile) (json.RawMessage, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	_ = w.WriteField("hospital_id", strconv.FormatUint(hospitalID, 10))
	_ = w.WriteField("has_watermark", strconv.FormatBool(hasWatermark))
	for _, f := range files {
		part, err := w.CreateFormFile("files", f.Filename)
		if err != nil {
			return nil, err
		}
		if _, err := part.Write(f.Data); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/test", &buf)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", w.FormDataContentType())

	var out json.RawMessage
	if err := c.do(req, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) do(req *http.Request, out interface{}) error {
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("engine: %w", err)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return fmt.Errorf("engine: %w", err)
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("engine: %s returned %d: %s", req.URL.Path, resp.StatusCode, strings.TrimSpace(string(data)))
	}
	return json.Unmarshal(data, out)
}
