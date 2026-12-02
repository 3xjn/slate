package embed

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func weightsFile(t *testing.T, header string, values any) []byte {
	t.Helper()
	var data bytes.Buffer
	if err := binary.Write(&data, binary.LittleEndian, uint64(len(header))); err != nil {
		t.Fatal(err)
	}
	data.WriteString(header)
	if err := binary.Write(&data, binary.LittleEndian, values); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func TestSafetensorsDTypes(t *testing.T) {
	for _, tc := range []struct {
		dtype  string
		values any
	}{
		{"F32", []float32{1.5, -2, 0, 0.5}},
		{"F16", []uint16{0x3e00, 0xc000, 0x0000, 0x3800}},
		{"BF16", []uint16{0x3fc0, 0xc000, 0x0000, 0x3f00}},
	} {
		t.Run(tc.dtype, func(t *testing.T) {
			header := fmt.Sprintf(`{"embeddings":{"dtype":%q,"shape":[2,2],"data_offsets":[0,%d]},"__metadata__":{}}  `, tc.dtype, binary.Size(tc.values))
			got, rows, dim, err := parseWeights(weightsFile(t, header, tc.values))
			if err != nil || rows != 2 || dim != 2 || !slices.Equal(got, []float32{1.5, -2, 0, 0.5}) {
				t.Fatalf("got %v, %d × %d, %v", got, rows, dim, err)
			}
		})
	}
	if float64(halfFloat(1)) != math.Ldexp(1, -24) || math.Float32bits(halfFloat(0x8000)) != 0x80000000 || !math.IsInf(float64(halfFloat(0x7c00)), 1) {
		t.Fatal("invalid binary16 conversion")
	}
}

func TestSafetensorsRejectsInvalidFiles(t *testing.T) {
	var length [8]byte
	binary.LittleEndian.PutUint64(length[:], math.MaxUint64)
	valid := weightsFile(t, `{"embeddings":{"dtype":"F32","shape":[1,2],"data_offsets":[0,8]}}`, [2]float32{})
	for name, data := range map[string][]byte{
		"empty":      nil,
		"length":     length[:],
		"truncated":  valid[:len(valid)-1],
		"bad name":   weightsFile(t, `{"weights":{"dtype":"F32","shape":[1,2],"data_offsets":[0,8]}}`, [2]float32{}),
		"bad dtype":  weightsFile(t, `{"embeddings":{"dtype":"I32","shape":[1,2],"data_offsets":[0,8]}}`, [2]float32{}),
		"bad shape":  weightsFile(t, `{"embeddings":{"dtype":"F32","shape":[1,3],"data_offsets":[0,8]}}`, [2]float32{}),
		"bad offset": weightsFile(t, `{"embeddings":{"dtype":"F32","shape":[1,2],"data_offsets":[1,8]}}`, [2]float32{}),
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, _, err := parseWeights(data); err == nil {
				t.Fatal("accepted invalid safetensors file")
			}
		})
	}
}

const tokenizerJSON = `{
	"added_tokens":[{"id":1,"content":"[MASK]","special":true}],
	"normalizer":{"type":"BertNormalizer","clean_text":true,"handle_chinese_chars":true,"lowercase":true,"strip_accents":null},
	"pre_tokenizer":{"type":"BertPreTokenizer"},
	"model":{"type":"WordPiece","unk_token":"[UNK]","continuing_subword_prefix":"##","max_input_chars_per_word":12,
		"vocab":{"[UNK]":0,"[MASK]":1,"cafe":2,"play":3,"##er":4,"##s":5,"!":6,"中":7,"文":8,"—":9,"$":10}}
}`

func TestBERTWordPiece(t *testing.T) {
	tokenizer, err := parseTokenizer([]byte(tokenizerJSON))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		text string
		want []int
	}{
		{"\x00CAFÉ\tplay\x00ers! 中文—$", []int{2, 3, 4, 5, 6, 7, 8, 9, 10}},
		{"cafe\u0301 [MASK] played", []int{2, 1}},
		{"playersssssss cafe", []int{2}},
		{"☃", nil},
		{strings.Repeat("play ", 513), slices.Repeat([]int{3}, 512)},
	} {
		if got := tokenizer.encode(tc.text); !slices.Equal(got, tc.want) {
			t.Errorf("encode(%q) = %v, want %v", tc.text, got, tc.want)
		}
	}
	if _, err := parseTokenizer([]byte(strings.Replace(tokenizerJSON, `"WordPiece"`, `"BPE"`, 1))); err == nil {
		t.Fatal("accepted BPE")
	}
}

func TestNormalizedMeanPooling(t *testing.T) {
	tokenizer, err := parseTokenizer([]byte(tokenizerJSON))
	if err != nil {
		t.Fatal(err)
	}
	weights := make([]float32, 2*len(tokenizer.vocab))
	copy(weights[4:8], []float32{3, 0, 0, 4}) // cafe, play
	m := Model{tokenizer, weights, 2}
	a, b := m.Embed("cafe ☃ play"), m.Embed("café")
	if !slices.Equal(a, []float32{0.6, 0.8}) || !slices.Equal(b, []float32{1, 0}) {
		t.Fatalf("unexpected vectors: %v, %v", a, b)
	}
	if cos := a[0]*b[0] + a[1]*b[1]; cos != 0.6 {
		t.Fatalf("cosine = %f", cos)
	}
	if m.Embed("☃") != nil || m.Embed("!") != nil {
		t.Fatal("expected nil vectors for unknown or zero-weight terms")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestAssetDownloadRejectsPartialFilesAndReusesCache(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "models", Name)
	body := "example model asset"
	asset := asset{"example", int64(len(body)), fmt.Sprintf("%x", sha256.Sum256([]byte(body)))}
	calls := 0
	responses := []string{body[:5], strings.Repeat("x", len(body)), body}
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != modelURL+asset.name || req.Method != http.MethodGet || req.Header.Get("Authorization") != "" {
			t.Fatalf("unexpected request: %v", req)
		}
		defer func() { calls++ }()
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(responses[calls]))}, nil
	})}
	for range 2 {
		if _, err := asset.read(context.Background(), client, dir); err == nil {
			t.Fatal("invalid download succeeded")
		}
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
			t.Fatalf("partial download left files: %v (%v)", entries, err)
		}
	}
	for range 2 {
		data, err := asset.read(context.Background(), client, dir)
		if err != nil || string(data) != body {
			t.Fatalf("read %q: %v", data, err)
		}
	}
	if calls != 3 {
		t.Fatalf("made %d requests, want 3", calls)
	}
}
