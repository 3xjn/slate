package store

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/asher/swatch/internal/embed"
	"github.com/asher/swatch/internal/registry"
)

func TestRegistryPersistenceAndRemoval(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SWATCH_CACHE_DIR", dir)
	ctx := context.Background()
	s, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	config, err := registry.Custom("acme", "https://example.com/registry.json", "https://example.com/items/{name}.json", "@acme")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Add(ctx, config); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(ctx, config); err == nil {
		t.Fatal("duplicate registry accepted")
	}
	reloaded, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	all, err := reloaded.Registries()
	if err != nil || len(all) != 3 || all[2] != config {
		t.Fatalf("unexpected registries: %v (%v)", all, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "registries.json")); err != nil {
		t.Fatal(err)
	}
	idx, err := s.Index()
	if err != nil {
		t.Fatal(err)
	}
	item := registry.Item{ID: "@acme/widget"}
	idx.Catalogs[config.Name] = Catalog{config, []registry.Item{item}}
	idx.Vectors["model"] = map[string][]float32{item.Hash(): {1}}
	if err := s.SaveIndex(idx); err != nil {
		t.Fatal(err)
	}
	if err := reloaded.Remove(ctx, "coss"); err == nil {
		t.Fatal("built-in registry removed")
	}
	if err := reloaded.Remove(ctx, config.Name); err != nil {
		t.Fatal(err)
	}
	all, err = s.Registries()
	if err != nil || len(all) != 2 {
		t.Fatalf("removal did not persist: %v (%v)", all, err)
	}
	idx, err = s.Index()
	if err != nil || len(idx.Catalogs) != 0 || len(idx.Vectors) != 0 {
		t.Fatalf("removed registry still cached: %+v (%v)", idx, err)
	}
}

func TestSyncReembedsOnlyChangedItems(t *testing.T) {
	t.Setenv("SWATCH_CACHE_DIR", t.TempDir())
	var revision, requested atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/registry.json", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"items":[{"name":"slider","type":"registry:ui","description":"revision %d"},{"name":"panel","type":"registry:block"}]}`, revision.Load())
	})
	mux.HandleFunc("/v1/embeddings", func(w http.ResponseWriter, r *http.Request) {
		var request struct{ Input []string }
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var embeddings []map[string]any
		for i := range request.Input {
			embeddings = append(embeddings, map[string]any{"index": i, "embedding": []float32{1, 2}})
			requested.Add(1)
		}
		json.NewEncoder(w).Encode(map[string]any{"data": embeddings})
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	ctx := context.Background()
	s, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	config, err := registry.Custom("acme", server.URL+"/registry.json", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Add(ctx, config); err != nil {
		t.Fatal(err)
	}
	provider, err := embed.FromEnv(server.Client(), server.URL, "local-test")
	if err != nil {
		t.Fatal(err)
	}
	sync := func(client *embed.Client, embedded, reused int) {
		t.Helper()
		report, err := s.Sync(ctx, server.Client(), []string{config.Name}, client, false)
		if err != nil || report.Items != 2 || report.Embedded != embedded || report.Reused != reused {
			t.Fatalf("unexpected sync: %+v (%v)", report, err)
		}
	}
	sync(provider, 2, 0)
	sync(provider, 0, 2)
	revision.Add(1)
	sync(nil, 0, 0)
	sync(provider, 1, 1)
	idx, err := s.Index()
	if err != nil || requested.Load() != 3 || len(idx.Vectors[provider.Space()]) != 2 {
		t.Fatalf("unexpected vectors: count=%d requested=%d err=%v", len(idx.Vectors[provider.Space()]), requested.Load(), err)
	}
}
