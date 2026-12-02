package embed

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
)

const (
	Name     = "potion-base-8M"
	revision = "bf8b056651a2c21b8d2565580b8569da283cab23"
	modelURL = "https://huggingface.co/minishlab/" + Name + "/resolve/" + revision + "/"
	// Change the version when tokenization or pooling changes.
	Space = Name + "/" + revision + "/v1"
)

var weightsAsset = asset{"model.safetensors", 30236760, "f65d0f325faadc1e121c319e2faa41170d3fa07d8c89abd48ca5358d9a223de2"}
var tokenizerAsset = asset{"tokenizer.json", 683666, "e67e803f624fb4d67dea1c730d06e1067e1b14d830e2c2202569e3ef0f70bb50"}

type Model struct {
	tokenizer tokenizer
	weights   []float32
	dim       int
}

func Open(ctx context.Context, client *http.Client, cacheDir string) (*Model, error) {
	dir := filepath.Join(cacheDir, "models", Name)
	tokenizerData, err := tokenizerAsset.read(ctx, client, dir)
	if err != nil {
		return nil, err
	}
	tok, err := parseTokenizer(tokenizerData)
	if err != nil {
		return nil, fmt.Errorf("%s tokenizer: %w", Name, err)
	}
	weightData, err := weightsAsset.read(ctx, client, dir)
	if err != nil {
		return nil, err
	}
	weights, rows, dim, err := parseWeights(weightData)
	if err != nil {
		return nil, fmt.Errorf("%s weights: %w", Name, err)
	}
	if rows != len(tok.vocab) {
		return nil, fmt.Errorf("%s has %d embedding rows for %d tokens", Name, rows, len(tok.vocab))
	}
	return &Model{tokenizer: tok, weights: weights, dim: dim}, nil
}

func (m *Model) Dimensions() int { return m.dim }

// Embed returns a unit vector, or nil if the text has no usable tokens.
func (m *Model) Embed(text string) []float32 {
	ids := m.tokenizer.encode(text)
	if len(ids) == 0 {
		return nil
	}
	vector := make([]float32, m.dim)
	for _, id := range ids {
		start := id * m.dim
		for i, value := range m.weights[start : start+m.dim] {
			vector[i] += value
		}
	}
	var sum float64
	for i := range vector {
		vector[i] /= float32(len(ids))
		value := float64(vector[i])
		sum += value * value
	}
	if sum == 0 || math.IsInf(sum, 0) || math.IsNaN(sum) {
		return nil
	}
	norm := math.Sqrt(sum)
	for i := range vector {
		vector[i] = float32(float64(vector[i]) / norm)
	}
	return vector
}

type asset struct {
	name string
	size int64
	hash string
}

func (a asset) read(ctx context.Context, client *http.Client, dir string) ([]byte, error) {
	path := filepath.Join(dir, a.name)
	data, err := os.ReadFile(path)
	if !os.IsNotExist(err) {
		return data, err
	}
	if err := a.download(ctx, client, path); err != nil {
		return nil, fmt.Errorf("download %s %s: %w", Name, a.name, err)
	}
	return os.ReadFile(path)
}

func (a asset) download(ctx context.Context, client *http.Client, path string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, modelURL+a.name, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %s", resp.Status)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, ".download-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(temp, hash), io.LimitReader(resp.Body, a.size+1))
	if err != nil {
		return err
	}
	if n != a.size || fmt.Sprintf("%x", hash.Sum(nil)) != a.hash {
		return fmt.Errorf("asset failed size or SHA-256 verification")
	}
	if err := temp.Sync(); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Rename(temp.Name(), path); err != nil {
		// Another process may have published the same asset while we downloaded it.
		if _, statErr := os.Stat(path); statErr != nil {
			return err
		}
	}
	return nil
}
