package store

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/asher/swatch/internal/embed"
	"github.com/asher/swatch/internal/registry"
)

type SyncResult struct {
	Registries []string `json:"registries"`
	Items      int      `json:"items"`
	Embedded   int      `json:"embedded"`
	Reused     int      `json:"reused"`
	Model      string   `json:"model,omitempty"`
	Dimensions int      `json:"dimensions,omitempty"`
	Warnings   []string `json:"warnings,omitempty"`
}

// Sync refreshes selected catalogs. It commits successful catalogs and embedding
// batches together, so a retry after a provider failure can reuse those vectors.
func (s Store) Sync(ctx context.Context, httpClient *http.Client, names []string, provider *embed.Client, missingOnly bool) (SyncResult, error) {
	report := SyncResult{Registries: []string{}}
	unlock, err := s.Lock(ctx)
	if err != nil {
		return report, err
	}
	defer unlock()
	all, err := s.Registries()
	if err != nil {
		return report, err
	}
	idx, err := s.Index()
	if err != nil {
		return report, err
	}
	changed := false
	var problems []error
	var items []registry.Item
	for _, name := range names {
		config, err := SelectRegistry(all, name)
		if err != nil {
			problems = append(problems, err)
			continue
		}
		if old, exists := idx.Catalogs[name]; missingOnly && exists && old.Registry == config {
			continue
		}
		catalog, warning, err := registry.FetchCatalog(ctx, httpClient, config)
		if warning != nil {
			report.Warnings = append(report.Warnings, fmt.Sprintf("%s docs: %v", config.Name, warning))
		}
		if err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", config.Name, err))
			continue
		}
		if warning != nil && idx.Catalogs[name].Registry == config {
			keepDocs(catalog, idx.Catalogs[name].Items)
		}
		idx.Catalogs[name] = Catalog{config, catalog}
		items = append(items, catalog...)
		report.Registries = append(report.Registries, name)
		report.Items += len(catalog)
		changed = true
	}
	if provider != nil {
		if err := embedItems(ctx, idx, items, provider, &report); err != nil {
			problems = append(problems, err)
		}
	}
	if changed {
		idx.PruneVectors()
		if err := s.SaveIndex(idx); err != nil {
			return report, fmt.Errorf("save cache: %w", err)
		}
	}
	for _, problem := range problems {
		report.Warnings = append(report.Warnings, problem.Error())
	}
	return report, errors.Join(problems...)
}

func keepDocs(items, previous []registry.Item) {
	docs := make(map[string]registry.Item)
	for _, item := range previous {
		if item.Type == "registry:ui" && item.DocsURL != "" {
			docs[item.ID] = item
		}
	}
	for i, item := range items {
		old, exists := docs[item.ID]
		if item.Type == "registry:ui" && exists {
			items[i].DocsURL = old.DocsURL
			if item.Description == "" {
				items[i].Description = old.Description
			}
			if item.Title == strings.ReplaceAll(strings.ReplaceAll(item.Name, "-", " "), "_", " ") {
				items[i].Title = old.Title
			}
		}
	}
}

func embedItems(ctx context.Context, idx Index, items []registry.Item, provider *embed.Client, report *SyncResult) error {
	report.Model = provider.Model()
	space := provider.Space()
	vectors := idx.Vectors[space]
	if vectors == nil {
		vectors = make(map[string][]float32)
		idx.Vectors[space] = vectors
	}
	for _, vector := range vectors {
		report.Dimensions = len(vector)
		break
	}
	var hashes, texts []string
	for _, item := range items {
		hash := item.Hash()
		if len(vectors[hash]) > 0 {
			report.Reused++
			continue
		}
		hashes = append(hashes, hash)
		texts = append(texts, item.EmbeddingText())
	}
	for start := 0; start < len(texts); start += provider.BatchSize() {
		end := min(start+provider.BatchSize(), len(texts))
		batch, err := provider.Embed(ctx, texts[start:end], false)
		if err != nil {
			return err
		}
		if report.Dimensions != 0 && report.Dimensions != len(batch[0]) {
			return fmt.Errorf("%s returned %d dimensions, cached vectors use %d; configure a distinct embedding model or clear the index", provider.Model(), len(batch[0]), report.Dimensions)
		}
		report.Dimensions = len(batch[0])
		for i, vector := range batch {
			vectors[hashes[start+i]] = vector
		}
		report.Embedded += len(batch)
	}
	return nil
}

func SelectRegistry(all []registry.Registry, name string) (registry.Registry, error) {
	name = strings.TrimPrefix(name, "@")
	for _, r := range all {
		if r.Name == name {
			return r, nil
		}
	}
	return registry.Registry{}, fmt.Errorf("unknown registry %q", name)
}

// Catalogs loads snapshots and fetches missing catalogs only. A usable subset
// stays available if a different registry is unreachable.
func (s Store) Catalogs(ctx context.Context, client *http.Client, filter string, provider *embed.Client) ([]registry.Item, Index, []string, error) {
	all, err := s.Registries()
	if err != nil {
		return nil, Index{}, nil, err
	}
	if filter != "" {
		selected, err := SelectRegistry(all, filter)
		if err != nil {
			return nil, Index{}, nil, err
		}
		all = []registry.Registry{selected}
	}
	idx, err := s.Index()
	if err != nil {
		return nil, Index{}, nil, err
	}
	var missing []string
	for _, r := range all {
		if catalog, exists := idx.Catalogs[r.Name]; !exists || catalog.Registry != r {
			missing = append(missing, r.Name)
		}
	}
	var warnings []string
	var syncErr error
	if len(missing) > 0 {
		report, err := s.Sync(ctx, client, missing, provider, true)
		warnings, syncErr = report.Warnings, err
		idx, err = s.Index()
		if err != nil {
			return nil, idx, warnings, err
		}
	}
	items := []registry.Item{}
	available := false
	for _, r := range all {
		if catalog, exists := idx.Catalogs[r.Name]; exists && catalog.Registry == r {
			available = true
			items = append(items, catalog.Items...)
		}
	}
	if !available && syncErr != nil {
		return nil, idx, warnings, syncErr
	}
	registry.Sort(items)
	return items, idx, warnings, nil
}
