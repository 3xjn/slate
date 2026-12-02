package store

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3xjn/slate/internal/embed"
	"github.com/3xjn/slate/internal/embed/testmodel"
	"github.com/3xjn/slate/internal/registry"
)

func TestRegistryPersistenceAndRemoval(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SLATE_CACHE_DIR", dir)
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
	idx.Vectors[embed.Space] = map[string][]float32{item.Hash(): {1}}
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
	dir := t.TempDir()
	t.Setenv("SLATE_CACHE_DIR", dir)
	testmodel.Write(t, dir)
	revision, requests := 0, 0
	const catalogURL = "https://example.com/registry.json"
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != catalogURL {
			t.Fatalf("unexpected request: %s", r.URL)
		}
		requests++
		body := fmt.Sprintf(`{"items":[{"name":"slider","type":"registry:ui","description":"revision %d"},{"name":"panel","type":"registry:block"}]}`, revision)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	ctx := context.Background()
	s, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	config, err := registry.Custom("acme", catalogURL, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Add(ctx, config); err != nil {
		t.Fatal(err)
	}
	model, err := s.Model(ctx, client)
	if err != nil {
		t.Fatal(err)
	}
	sync := func(model *embed.Model, embedded, reused int) {
		t.Helper()
		report, err := s.Sync(ctx, client, []string{config.Name}, model)
		if err != nil || report.Items != 2 || report.Embedded != embedded || report.Reused != reused {
			t.Fatalf("unexpected sync: %+v (%v)", report, err)
		}
		if model != nil && (report.Dimensions != 2 || report.Model != embed.Name) {
			t.Fatalf("unexpected embedding model: %+v", report)
		}
	}
	sync(model, 2, 0)
	sync(model, 0, 2)
	revision++
	sync(nil, 0, 0)
	sync(model, 1, 1)
	idx, err := s.Index()
	if err != nil || requests != 4 || len(idx.Vectors[embed.Space]) != 2 {
		t.Fatalf("unexpected cache: %d vectors, %d requests, %v", len(idx.Vectors[embed.Space]), requests, err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
