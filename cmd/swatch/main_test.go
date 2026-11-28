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
)

func TestCustomRegistryCommands(t *testing.T) {
	t.Setenv("SWATCH_CACHE_DIR", t.TempDir())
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
			t.Fatalf("swatch %v: %v (%s)", args, err, &stderr)
		}
		if err := json.Unmarshal(stdout.Bytes(), result); err != nil {
			t.Fatalf("swatch %v produced invalid JSON: %s", args, &stdout)
		}
	}
	run(&map[string]any{}, "registry", "add", "acme", server.URL+"/registry.json", "--install-prefix", "@acme")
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
