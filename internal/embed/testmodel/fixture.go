// Package testmodel writes a small Model2Vec cache for network-free tests.
package testmodel

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func Write(t *testing.T, cacheDir string) {
	t.Helper()
	dir := filepath.Join(cacheDir, "models", "potion-base-8M")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	tokenizer := `{
		"normalizer":{"type":"BertNormalizer","clean_text":true,"handle_chinese_chars":true,"lowercase":true},
		"pre_tokenizer":{"type":"BertPreTokenizer"},
		"model":{"type":"WordPiece","unk_token":"[UNK]","continuing_subword_prefix":"##","max_input_chars_per_word":100,
			"vocab":{"[UNK]":0,"chat":1,"conversation":2,"thread":3,"inbox":4,"slider":5,"panel":6}}
	}`
	if err := os.WriteFile(filepath.Join(dir, "tokenizer.json"), []byte(tokenizer), 0o600); err != nil {
		t.Fatal(err)
	}
	header := `{"embeddings":{"dtype":"F32","shape":[7,2],"data_offsets":[0,56]}}`
	var weights bytes.Buffer
	for _, value := range []any{uint64(len(header)), []byte(header), []float32{
		0, 0, // [UNK]
		1, 0, // chat
		2, 0, // conversation
		3, 0, // thread
		1, 0, // inbox
		0, 1, // slider
		0, 2, // panel
	}} {
		if err := binary.Write(&weights, binary.LittleEndian, value); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "model.safetensors"), weights.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}
