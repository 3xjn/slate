package registry

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestCatalogFormatsAndEnrichment(t *testing.T) {
	wrapped := `{"items":[{"name":"autocomplete","type":"registry:ui"},{"name":"p-autocomplete-1","type":"registry:block","description":"Basic autocomplete"}]}`
	parsed, err := parseCatalog([]byte(wrapped))
	if err != nil {
		t.Fatal(err)
	}
	items := []Item{parsed.Items[0].Item, parsed.Items[1].Item}
	items[0].Title = "autocomplete"
	docs := "# Components\r\n- [Autocomplete](https://coss.com/ui/docs/components/autocomplete.md): Suggests options as you type.\r\n- [Example](https://coss.com/ui/docs/components/p-autocomplete-1.md): Demo.\r\n"
	enrich(items, docs)
	if items[0].Description != "Suggests options as you type." || items[0].Title != "Autocomplete" ||
		items[0].DocsURL != "https://coss.com/ui/docs/components/autocomplete.md" {
		t.Fatalf("unexpected component: %+v", items[0])
	}
	if items[1].DocsURL != "" || items[1].Description != "Basic autocomplete" {
		t.Fatalf("particle changed during enrichment: %+v", items[1])
	}
	flat := `[{"name":"chart","type":"registry:ui","meta":{"links":{"radix":{"docs":"https://example.com/chart"}}}},{"name":"other","type":"registry:block","meta":{"links":["arbitrary","metadata"]}}]`
	parsed, err = parseCatalog([]byte(flat))
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Items) != 2 || parsed.Items[0].docURL() != "https://example.com/chart" {
		t.Fatalf("unexpected flat index: %+v", parsed.Items)
	}
	if _, err := parseCatalog([]byte(`{}`)); err == nil {
		t.Fatal("expected missing-items error")
	}
}

func TestCustomCatalogIncludes(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/r/registry.json", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"include":["components/registry.json"],"items":[{"name":"grid","type":"registry:ui"}]}`)
	})
	mux.HandleFunc("/r/components/registry.json", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"items":[{"name":"status-board","type":"registry:block"}]}`)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	config, err := Custom("acme", server.URL+"/r/registry.json", "", "")
	if err != nil {
		t.Fatal(err)
	}
	items, warning, err := FetchCatalog(context.Background(), server.Client(), config)
	if warning != nil || err != nil || len(items) != 2 {
		t.Fatalf("items=%v warning=%v err=%v", items, warning, err)
	}
	if items[1].ID != "@acme/status-board" || config.Install(items[1].Name) != "npx shadcn@latest add "+server.URL+"/r/status-board.json" {
		t.Fatalf("unexpected included item or install command: %+v", items[1])
	}
}

func TestExports(t *testing.T) {
	tsx := `
export const Widget = forwardRef(() => null)
export interface WidgetProps {}
export type WidgetMode = "small" | "large"
export default function Particle() { return null }
export async function loadWidget() {}
export { Widget, type WidgetProps as Props, Hidden as Visible }
export type { State } from "./state"
export * as Primitives from "./primitives"
// export const CommentedOut = 0
/*
export interface AlsoCommented {}
*/
const sampleUrl = "https://example.com/"
`
	tsx += "const example = `\nexport const InsideTemplate = true\n`\n"
	want := []string{"Particle", "Primitives", "Props", "State", "Visible", "Widget", "WidgetMode", "WidgetProps", "loadWidget"}
	got := Exports([]File{{Path: "widget.tsx", Content: tsx}, {Path: "notes.md", Content: "export const Ignored = 1"}})
	if !slices.Equal(got, want) {
		t.Fatalf("exports = %v, want %v", got, want)
	}
}
