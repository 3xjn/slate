package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/3xjn/slate/internal/embed"
	"github.com/3xjn/slate/internal/registry"
)

type Store struct {
	cache  string
	config string
}

func Open() (Store, error) {
	if dir := os.Getenv("SLATE_CACHE_DIR"); dir != "" {
		return Store{dir, dir}, nil
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return Store{}, err
	}
	config, err := os.UserConfigDir()
	if err != nil {
		return Store{}, err
	}
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		cache, config = local, local
	}
	return Store{filepath.Join(cache, "slate"), filepath.Join(config, "slate")}, nil
}

type Catalog struct {
	Registry registry.Registry `json:"registry"`
	Items    []registry.Item   `json:"items"`
}

type Index struct {
	Catalogs map[string]Catalog              `json:"catalogs"`
	Vectors  map[string]map[string][]float32 `json:"vectors,omitempty"`
}

func (s Store) Index() (Index, error) {
	var idx Index
	err := read(filepath.Join(s.cache, "index.json"), &idx)
	if idx.Catalogs == nil {
		idx.Catalogs = make(map[string]Catalog)
	}
	if idx.Vectors == nil {
		idx.Vectors = make(map[string]map[string][]float32)
	}
	for space := range idx.Vectors {
		if space != embed.Space {
			delete(idx.Vectors, space)
		}
	}
	return idx, err
}

func (s Store) Model(ctx context.Context, client *http.Client) (*embed.Model, error) {
	return embed.Open(ctx, client, s.cache)
}

func (s Store) SaveIndex(idx Index) error {
	return write(filepath.Join(s.cache, "index.json"), idx)
}

func (idx Index) PruneVectors() {
	used := make(map[string]bool)
	for _, catalog := range idx.Catalogs {
		for _, item := range catalog.Items {
			used[item.Hash()] = true
		}
	}
	for space, vectors := range idx.Vectors {
		for hash := range vectors {
			if !used[hash] {
				delete(vectors, hash)
			}
		}
		if len(vectors) == 0 {
			delete(idx.Vectors, space)
		}
	}
}

func (s Store) Registries() ([]registry.Registry, error) {
	var custom []registry.Registry
	err := read(filepath.Join(s.config, "registries.json"), &custom)
	return append(registry.Defaults(), custom...), err
}

func (s Store) Add(ctx context.Context, r registry.Registry) error {
	unlock, err := s.Lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	all, err := s.Registries()
	if err != nil {
		return err
	}
	for _, existing := range all {
		if existing.Name == r.Name {
			return fmt.Errorf("registry %q already exists", r.Name)
		}
	}
	custom := all[len(registry.Defaults()):]
	return write(filepath.Join(s.config, "registries.json"), append(custom, r))
}

func (s Store) Remove(ctx context.Context, name string) error {
	unlock, err := s.Lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	all, err := s.Registries()
	if err != nil {
		return err
	}
	for i, r := range all {
		if r.Name != name {
			continue
		}
		builtins := len(registry.Defaults())
		if i < builtins {
			return fmt.Errorf("registry %q is built in", name)
		}
		idx, err := s.Index()
		if err != nil {
			return err
		}
		if _, exists := idx.Catalogs[name]; exists {
			delete(idx.Catalogs, name)
			idx.PruneVectors()
			if err := s.SaveIndex(idx); err != nil {
				return err
			}
		}
		return write(filepath.Join(s.config, "registries.json"), append(all[builtins:i], all[i+1:]...))
	}
	return fmt.Errorf("unknown registry %q", name)
}

func (s Store) Lock(ctx context.Context) (func(), error) {
	if err := os.MkdirAll(s.config, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(s.config, ".lock")
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		unlock, busy, err := tryLock(path)
		if err != nil {
			return nil, fmt.Errorf("lock slate store: %w", err)
		}
		if !busy {
			return unlock, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func read(path string, data any) error {
	f, err := openSnapshot(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	if err := json.NewDecoder(f).Decode(data); err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	return nil
}

func write(path string, data any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".slate-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err := json.NewEncoder(f).Encode(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
