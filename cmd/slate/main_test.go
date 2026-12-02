package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/3xjn/slate/internal/embed"
	"github.com/3xjn/slate/internal/embed/testmodel"
	"github.com/3xjn/slate/internal/registry"
	"github.com/3xjn/slate/internal/store"
)

func TestCustomRegistryCommands(t *testing.T) {
	t.Setenv("SLATE_CACHE_DIR", t.TempDir())
	mux := http.NewServeMux()
	mux.HandleFunc("/registry.json", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"items":[{"name":"inbox","type":"registry:block","description":"Grouped message threads","categories":["chat"]}]}`)
	})
	mux.HandleFunc("/inbox.json", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"name":"inbox","type":"registry:block","dependencies":["lucide-react"],"docs":"Set the initial thread.","files":[{"path":"inbox.tsx","content":"export const Inbox = () => null"}]}`)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	var stdout, stderr bytes.Buffer
	app := app{server.Client(), &stdout, &stderr}
	run := func(result any, args ...string) {
		t.Helper()
		stdout.Reset()
		stderr.Reset()
		if err := app.run(context.Background(), append(args, "--json")); err != nil {
			t.Fatalf("slate %v: %v (%s)", args, err, &stderr)
		}
		if err := json.Unmarshal(stdout.Bytes(), result); err != nil {
			t.Fatalf("slate %v produced invalid JSON: %s", args, &stdout)
		}
	}
	run(&map[string]any{}, "registry", "add", "acme", server.URL+"/registry.json", "--install-prefix", "@acme")
	run(&map[string]any{}, "sync", "--registry", "acme", "--no-embed")
	var found struct {
		Mode    string
		Results []struct{ ID string }
	}
	run(&found, "search", "conversation", "--registry", "@acme", "--type", "block", "--offline")
	if found.Mode != "lexical" || len(found.Results) != 1 || found.Results[0].ID != "@acme/inbox" {
		t.Fatalf("unexpected search: %+v", found)
	}
	var listed []struct{ ID string }
	run(&listed, "list", "--registry", "acme", "--category", "CHAT")
	if len(listed) != 1 || listed[0].ID != "@acme/inbox" {
		t.Fatalf("unexpected list: %+v", listed)
	}
	var view itemView
	run(&view, "show", "acme/inbox", "--source", "--docs")
	if view.Install != "npx shadcn@latest add @acme/inbox" || !slices.Equal(view.Exports, []string{"Inbox"}) ||
		!slices.Equal(view.Dependencies, []string{"lucide-react"}) || len(view.Files) != 1 || view.Docs != "Set the initial thread." {
		t.Fatalf("unexpected item details: %+v", view)
	}
	run(&map[string]any{}, "registry", "remove", "acme")
	var configs []map[string]any
	run(&configs, "registry", "list")
	if len(configs) != 2 {
		t.Fatalf("unexpected registries: %+v", configs)
	}
}

func TestSearchBackfillsLocalVectorsAndSkipsModelOffline(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SLATE_CACHE_DIR", dir)
	s, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	idx, err := s.Index()
	if err != nil {
		t.Fatal(err)
	}
	coss := registry.Defaults()[0]
	inbox := registry.Item{ID: "@coss/inbox", Name: "inbox", Registry: "coss", Type: "registry:block"}
	slider := registry.Item{ID: "@coss/slider", Name: "slider", Registry: "coss", Type: "registry:ui"}
	idx.Catalogs["coss"] = store.Catalog{Registry: coss, Items: []registry.Item{slider, inbox}}
	idx.Vectors["legacy"] = map[string][]float32{inbox.Hash(): {0, 1}, slider.Hash(): {1, 0}}
	if err := s.SaveIndex(idx); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	a := app{&http.Client{Transport: denyNetwork{t}}, &out, &errOut}
	type result struct {
		Mode    string
		Results []struct{ ID string }
	}
	run := func(args ...string) result {
		t.Helper()
		out.Reset()
		errOut.Reset()
		if err := a.run(context.Background(), append([]string{"search", "conversation", "--json"}, args...)); err != nil {
			t.Fatalf("search: %v", err)
		}
		var got result
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := run("--offline"); got.Mode != "lexical" || len(got.Results) != 0 {
		t.Fatalf("offline search = %+v", got)
	}
	testmodel.Write(t, dir)
	if got := run("--registry", "coss", "--limit", "1"); got.Mode != "hybrid" || len(got.Results) != 1 || got.Results[0].ID != inbox.ID {
		t.Fatalf("hybrid search = %+v", got)
	}
	idx, err = s.Index()
	if err != nil || len(idx.Vectors) != 1 || len(idx.Vectors[embed.Space]) != 2 {
		t.Fatalf("backfill did not persist: %+v (%v)", idx.Vectors, err)
	}
	if got := run("--registry", "coss", "--limit", "1"); got.Mode != "hybrid" || len(got.Results) != 1 || got.Results[0].ID != inbox.ID {
		t.Fatalf("cached hybrid search = %+v", got)
	}
}

type denyNetwork struct{ t *testing.T }

func (d denyNetwork) RoundTrip(req *http.Request) (*http.Response, error) {
	d.t.Fatalf("unexpected request: %s", req.URL)
	return nil, nil
}
