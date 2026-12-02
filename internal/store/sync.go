package store

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/3xjn/slate/internal/embed"
	"github.com/3xjn/slate/internal/registry"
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

// Sync refreshes selected catalogs and saves their local embeddings together.
func (s Store) Sync(ctx context.Context, httpClient *http.Client, names []string, model *embed.Model) (SyncResult, error) {
	return s.sync(ctx, httpClient, names, model, false)
}

func (s Store) sync(ctx context.Context, httpClient *http.Client, names []string, model *embed.Model, missingOnly bool) (SyncResult, error) {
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
			items = append(items, old.Items...)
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
	if model != nil {
		if err := embedItems(ctx, idx, items, model, &report); err != nil {
			problems = append(problems, err)
		}
	}
	if changed || report.Embedded > 0 {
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

func embedItems(ctx context.Context, idx Index, items []registry.Item, model *embed.Model, report *SyncResult) error {
	report.Model = embed.Name
	report.Dimensions = model.Dimensions()
	vectors := idx.Vectors[embed.Space]
	if vectors == nil {
		vectors = make(map[string][]float32)
		idx.Vectors[embed.Space] = vectors
	}
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return err
		}
		hash := item.Hash()
		if hasEmbedding(vectors, hash, report.Dimensions) {
			report.Reused++
			continue
		}
		vectors[hash] = model.Embed(item.EmbeddingText())
		report.Embedded++
	}
	return nil
}

func hasEmbedding(vectors map[string][]float32, hash string, dim int) bool {
	vector, exists := vectors[hash]
	return exists && (vector == nil || len(vector) == dim)
}

func needsEmbeddings(items []registry.Item, idx Index, model *embed.Model) bool {
	if model != nil {
		vectors := idx.Vectors[embed.Space]
		for _, item := range items {
			if !hasEmbedding(vectors, item.Hash(), model.Dimensions()) {
				return true
			}
		}
	}
	return false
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

// Catalogs loads snapshots and fills in missing catalogs and local vectors.
// A usable subset stays available if a different registry is unreachable.
func (s Store) Catalogs(ctx context.Context, client *http.Client, filter string, model *embed.Model, offline bool) ([]registry.Item, Index, []string, error) {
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
		if catalog, exists := idx.Catalogs[r.Name]; !exists || catalog.Registry != r || needsEmbeddings(catalog.Items, idx, model) {
			missing = append(missing, r.Name)
		}
	}
	var warnings []string
	var syncErr error
	if !offline && len(missing) > 0 {
		report, err := s.sync(ctx, client, missing, model, true)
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
	if !available && offline {
		return nil, idx, nil, fmt.Errorf("no cached catalogs available, run slate sync first")
	}
	registry.Sort(items)
	return items, idx, warnings, nil
}
