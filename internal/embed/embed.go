package embed

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	geminiModel = "gemini-embedding-001"
	openAIModel = "text-embedding-3-small"
	geminiSize  = 768
	geminiURL   = "https://generativelanguage.googleapis.com/v1beta/models/" + geminiModel + ":batchEmbedContents"
	openAIURL   = "https://api.openai.com/v1/embeddings"
)

type Client struct {
	http     *http.Client
	provider string
	endpoint string
	model    string
	key      string
}

func FromEnv(httpClient *http.Client, endpoint, model string) (*Client, error) {
	if endpoint == "" {
		endpoint = os.Getenv("SWATCH_EMBED_URL")
	}
	if model == "" {
		model = os.Getenv("SWATCH_EMBED_MODEL")
	}
	if endpoint != "" {
		u, err := url.Parse(endpoint)
		if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
			return nil, fmt.Errorf("invalid embedding URL")
		}
		u.Path = strings.TrimRight(u.Path, "/")
		switch {
		case u.Path == "":
			u.Path = "/v1/embeddings"
		case strings.HasSuffix(u.Path, "/v1"):
			u.Path += "/embeddings"
		}
		if model == "" {
			model = openAIModel
		}
		return &Client{httpClient, "custom", u.String(), model, os.Getenv("SWATCH_EMBED_API_KEY")}, nil
	}
	if key := os.Getenv("GEMINI_API_KEY"); key != "" {
		return &Client{httpClient, "gemini", geminiURL, geminiModel, key}, nil
	}
	if key := os.Getenv("OPENAI_API_KEY"); key != "" {
		return &Client{httpClient, "openai", openAIURL, openAIModel, key}, nil
	}
	return nil, nil
}

func (c *Client) Model() string { return c.model }

func (c *Client) Space() string {
	sum := sha256.Sum256([]byte(c.provider + "\x00" + c.endpoint + "\x00" + c.model + "\x00" + strconv.Itoa(c.dimension())))
	return fmt.Sprintf("%x", sum)
}

func (c *Client) dimension() int {
	switch c.provider {
	case "gemini":
		return geminiSize
	case "openai":
		return 1536
	}
	return 0 // The model on a custom server determines the dimensions.
}

func (c *Client) BatchSize() int {
	if c.provider == "custom" {
		return 16
	}
	return 100
}

type geminiRequest struct {
	Model   string `json:"model"`
	Content struct {
		Parts []map[string]string `json:"parts"`
	} `json:"content"`
	TaskType string `json:"taskType"`
	Size     int    `json:"outputDimensionality"`
}

func (c *Client) Embed(ctx context.Context, texts []string, query bool) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	vectors := make([][]float32, len(texts))
	if c.provider == "gemini" {
		requests := make([]geminiRequest, len(texts))
		for i, text := range texts {
			r := &requests[i]
			r.Model = "models/" + c.model
			r.Content.Parts = []map[string]string{{"text": text}}
			r.TaskType = "RETRIEVAL_DOCUMENT"
			if query {
				r.TaskType = "RETRIEVAL_QUERY"
			}
			r.Size = geminiSize
		}
		var resp struct {
			Embeddings []struct {
				Values []float32 `json:"values"`
			} `json:"embeddings"`
		}
		if err := c.post(ctx, map[string]any{"requests": requests}, &resp); err != nil {
			return nil, err
		}
		if len(resp.Embeddings) != len(texts) {
			return nil, fmt.Errorf("%s returned %d embeddings for %d inputs", c.model, len(resp.Embeddings), len(texts))
		}
		for i, embedding := range resp.Embeddings {
			vectors[i] = embedding.Values
		}
	} else {
		request := map[string]any{"model": c.model, "input": texts, "encoding_format": "float"}
		var resp struct {
			Data []struct {
				Index     int       `json:"index"`
				Embedding []float32 `json:"embedding"`
			} `json:"data"`
		}
		if err := c.post(ctx, request, &resp); err != nil {
			return nil, err
		}
		for _, item := range resp.Data {
			if item.Index < 0 || item.Index >= len(texts) || vectors[item.Index] != nil || len(item.Embedding) == 0 {
				return nil, fmt.Errorf("%s returned an invalid embedding at index %d", c.model, item.Index)
			}
			vectors[item.Index] = item.Embedding
		}
	}
	size := c.dimension()
	if size == 0 {
		size = len(vectors[0])
	}
	for _, vector := range vectors {
		if len(vector) != size || !normalize(vector) {
			return nil, fmt.Errorf("%s returned an invalid %d-dimensional embedding (expected %d)", c.model, len(vector), size)
		}
	}
	return vectors, nil
}

func normalize(vector []float32) bool {
	var sum float64
	for _, v := range vector {
		sum += float64(v) * float64(v)
	}
	if sum == 0 || math.IsInf(sum, 0) || math.IsNaN(sum) {
		return false
	}
	norm := math.Sqrt(sum)
	for i := range vector {
		vector[i] = float32(float64(vector[i]) / norm)
	}
	return true
}

func (c *Client) post(ctx context.Context, payload, result any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
		if err != nil {
			return fmt.Errorf("create %s embedding request: invalid URL", c.model)
		}
		req.Header.Set("Content-Type", "application/json")
		if c.provider == "gemini" {
			req.Header.Set("x-goog-api-key", c.key)
		} else if c.key != "" {
			req.Header.Set("Authorization", "Bearer "+c.key)
		}
		client := *c.http
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		resp, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if requestErr, ok := err.(*url.Error); ok {
				err = requestErr.Err
			}
			return fmt.Errorf("%s embedding request failed: %w", c.model, err)
		}
		if resp.StatusCode == http.StatusOK {
			err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(result)
			resp.Body.Close()
			if err != nil {
				return fmt.Errorf("decode %s embeddings: %w", c.model, err)
			}
			return nil
		}
		var failure struct {
			Error struct {
				Message string `json:"message"`
				Details []struct {
					Type       string `json:"@type"`
					RetryDelay string `json:"retryDelay"`
				} `json:"details"`
			} `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&failure)
		resp.Body.Close()
		message := strings.Join(strings.Fields(failure.Error.Message), " ")
		if c.key != "" {
			message = strings.ReplaceAll(message, c.key, "[redacted]")
		}
		if c.provider == "custom" {
			message = "" // A local server may include its credentials or input in error bodies.
		}
		retry := retryDelay(resp, attempt)
		if resp.StatusCode == http.StatusTooManyRequests {
			for _, detail := range failure.Error.Details {
				if delay, err := time.ParseDuration(detail.RetryDelay); detail.Type == "type.googleapis.com/google.rpc.RetryInfo" && err == nil {
					// Allow for server clock skew and the quota window boundary.
					retry = max(retry, delay+time.Second)
				}
			}
		}
		if attempt >= 2 || retry == 0 || retry > 65*time.Second {
			if message != "" {
				return fmt.Errorf("%s embeddings: HTTP %d: %s", c.model, resp.StatusCode, message)
			}
			return fmt.Errorf("%s embeddings: HTTP %d", c.model, resp.StatusCode)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(retry):
		}
	}
}

func retryDelay(resp *http.Response, attempt int) time.Duration {
	if resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode < 500 {
		return 0
	}
	value := resp.Header.Get("Retry-After")
	var delay time.Duration
	if seconds, err := strconv.Atoi(value); err == nil && seconds >= 0 && seconds <= 60 {
		delay = time.Duration(seconds) * time.Second
	} else if date, err := http.ParseTime(value); err == nil {
		delay = time.Until(date)
	} else if value != "" {
		return 0
	}
	if delay > 60*time.Second {
		return 0
	}
	return max(delay, time.Second<<attempt)
}
