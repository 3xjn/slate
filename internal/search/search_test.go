package search

import (
	"context"
	"math"
	"slices"
	"testing"

	"github.com/3xjn/slate/internal/embed"
	"github.com/3xjn/slate/internal/embed/testmodel"
	"github.com/3xjn/slate/internal/registry"
)

func item(name, kind, description string) registry.Item {
	return registry.Item{ID: "@test/" + name, Name: name, Type: "registry:" + kind, Description: description}
}

func TestTokenize(t *testing.T) {
	if got, want := tokenize("@coss/p-toggle-group-1, mapURLView and grouped suggestions"), []string{"coss", "toggle", "group", "map", "url", "view", "grouped", "suggestion"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestBM25FAndSynonyms(t *testing.T) {
	items := []registry.Item{
		item("autocomplete", "ui", "Pick a suggested option"),
		item("p-autocomplete-10", "block", "Autocomplete with grouped items"),
		item("progress", "ui", "Completion indicator"),
		item("toolbox", "ui", "Autocomplete"),
		item("input-group", "ui", "An input group for search"),
		item("scroll-area", "ui", "Horizontal scroll area"),
	}
	if got := Rank(items, "autocomplete", nil, nil, 1); len(got) != 1 || got[0].Name != "autocomplete" {
		t.Fatalf("general search should favor a named primitive, got %v", got)
	}
	if got := Rank(items, "grouped autocomplete suggestions", nil, nil, 1); len(got) != 1 || got[0].Name != "p-autocomplete-10" {
		t.Fatalf("specific search should favor a particle, got %v", got)
	}
	if got := Rank(items, "horizontal flight timeline stages", nil, nil, 1); len(got) != 1 || got[0].Name != "progress" {
		t.Fatalf("timeline synonyms should retrieve progress, got %v", got)
	}
}

func TestReciprocalRankFusionWithMockVectors(t *testing.T) {
	items := []registry.Item{
		item("toolbar", "ui", ""),
		item("p-float-1", "block", "Floating toolbar with layer toggles"),
		item("controls", "block", "Map layers"),
	}
	vectors := map[string][]float32{
		items[0].Hash(): {0, 1},
		items[1].Hash(): {0.8, 0.6},
		items[2].Hash(): {1, 0},
	}
	got := Rank(items, "floating toolbar", []float32{1, 0}, vectors, 3)
	if len(got) != 3 || got[0].Name != "p-float-1" || got[1].Name != "toolbar" || got[2].Name != "controls" {
		t.Fatalf("fusion order = %v", got)
	}
	if want := 1.0/61 + 1.0/62; math.Abs(got[0].Score-want) > 1e-12 {
		t.Fatalf("fusion score = %v, want %v", got[0].Score, want)
	}
}

func TestHybridRankingWithLocalEmbeddings(t *testing.T) {
	dir := t.TempDir()
	testmodel.Write(t, dir)
	model, err := embed.Open(context.Background(), nil, dir)
	if err != nil {
		t.Fatal(err)
	}
	items := []registry.Item{
		item("slider", "ui", "Panel"),
		item("thread", "block", "Conversation"),
		item("inbox", "block", "Inbox"),
	}
	vectors := make(map[string][]float32)
	for _, item := range items {
		vectors[item.Hash()] = model.Embed(item.EmbeddingText())
	}
	query := "chat thread"
	lexical := Rank(items, query, nil, nil, 3)
	hybrid := Rank(items, query, model.Embed(query), vectors, 3)
	if len(lexical) != 1 || len(hybrid) != 3 || hybrid[0].Name != "thread" || hybrid[1].Name != "inbox" || hybrid[0].Score <= hybrid[1].Score {
		t.Fatalf("lexical %v, hybrid %v", lexical, hybrid)
	}
}
