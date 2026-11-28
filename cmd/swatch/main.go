package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/asher/swatch/internal/embed"
	"github.com/asher/swatch/internal/registry"
	"github.com/asher/swatch/internal/search"
	"github.com/asher/swatch/internal/store"
)

const usage = `Usage: swatch <command> [options]

Commands:
  sync       Refresh catalogs and cache embeddings
  search     Find components and particles by description
  show       Inspect dependencies, exports, docs, and source
  list       Browse catalog items
  registry   List, add, or remove custom registries

Run swatch <command> --help for options.`

type app struct {
	client *http.Client
	out    io.Writer
	errOut io.Writer
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	app := app{&http.Client{Timeout: 45 * time.Second}, os.Stdout, os.Stderr}
	if err := app.run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "swatch:", err)
		os.Exit(1)
	}
}

func (a app) run(ctx context.Context, args []string) error {
	if len(args) == 0 || slices.Contains([]string{"--help", "-h", "help"}, args[0]) {
		_, err := fmt.Fprintln(a.out, usage)
		return err
	}
	var err error
	switch args[0] {
	case "sync":
		err = a.sync(ctx, args[1:])
	case "search":
		err = a.search(ctx, args[1:])
	case "show":
		err = a.show(ctx, args[1:])
	case "list":
		err = a.list(ctx, args[1:])
	case "registry":
		err = a.registry(ctx, args[1:])
	default:
		err = fmt.Errorf("unknown command %q (see swatch --help)", args[0])
	}
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	return err
}

func (a app) flags(command, usage string) (*flag.FlagSet, *bool) {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	f.Usage = func() {
		fmt.Fprintln(a.out, "Usage:", usage)
		f.SetOutput(a.out)
		f.PrintDefaults()
		f.SetOutput(io.Discard)
	}
	return f, f.Bool("json", false, "Print compact JSON")
}

// The standard flag parser ends at the first positional argument. Move options
// ahead of positional arguments so documented invocations work in either order.
func parse(f *flag.FlagSet, args []string) ([]string, error) {
	var options, positional []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if arg == "-" || !strings.HasPrefix(arg, "-") {
			positional = append(positional, arg)
			continue
		}
		options = append(options, arg)
		name, _, inline := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if opt := f.Lookup(name); opt != nil && !inline {
			boolean, ok := opt.Value.(interface{ IsBoolFlag() bool })
			if (!ok || !boolean.IsBoolFlag()) && i+1 < len(args) {
				i++
				options = append(options, args[i])
			}
		}
	}
	return positional, f.Parse(options)
}

func (a app) json(value any) error {
	encoder := json.NewEncoder(a.out)
	encoder.SetEscapeHTML(false)
	return encoder.Encode(value)
}

func embeddingFlags(f *flag.FlagSet) (*string, *string) {
	return f.String("embed-url", "", "OpenAI-compatible embeddings endpoint"),
		f.String("embed-model", "", "Model name for a custom embedding endpoint")
}

func (a app) sync(ctx context.Context, args []string) error {
	f, jsonOut := a.flags("sync", "swatch sync [options]")
	filter := f.String("registry", "", "Refresh only this registry")
	noEmbed := f.Bool("no-embed", false, "Refresh catalogs without requesting embeddings")
	endpoint, model := embeddingFlags(f)
	pos, err := parse(f, args)
	if err != nil {
		return err
	}
	if len(pos) != 0 {
		return fmt.Errorf("sync takes no positional arguments")
	}
	s, err := store.Open()
	if err != nil {
		return err
	}
	var provider *embed.Client
	if !*noEmbed {
		provider, err = embed.FromEnv(a.client, *endpoint, *model)
		if err != nil {
			return err
		}
	}
	configs, err := s.Registries()
	if err != nil {
		return err
	}
	if *filter != "" {
		config, err := store.SelectRegistry(configs, *filter)
		if err != nil {
			return err
		}
		configs = []registry.Registry{config}
	}
	names := make([]string, 0, len(configs))
	for _, config := range configs {
		names = append(names, config.Name)
	}
	report, syncErr := s.Sync(ctx, a.client, names, provider, false)
	if *jsonOut {
		return errors.Join(a.json(report), syncErr)
	}
	if syncErr == nil {
		a.warnings(report.Warnings)
	}
	fmt.Fprintf(a.out, "Synced %d items across %d registries.\n", report.Items, len(report.Registries))
	if report.Model != "" {
		fmt.Fprintf(a.out, "Embeddings (%s)  %d new, %d reused\n", report.Model, report.Embedded, report.Reused)
	}
	return syncErr
}

func (a app) search(ctx context.Context, args []string) error {
	f, jsonOut := a.flags("search", "swatch search <query> [options]")
	limit := f.Int("limit", 10, "Maximum results")
	filter := f.String("registry", "", "Search only this registry")
	kind := f.String("type", "all", "Item type (ui, block, or all)")
	offline := f.Bool("offline", false, "Use lexical search without requesting embeddings")
	endpoint, model := embeddingFlags(f)
	pos, err := parse(f, args)
	if err != nil {
		return err
	}
	query := strings.TrimSpace(strings.Join(pos, " "))
	if query == "" || *limit <= 0 {
		return fmt.Errorf("search requires a query and a positive --limit")
	}
	if err := validateType(*kind); err != nil {
		return err
	}
	s, err := store.Open()
	if err != nil {
		return err
	}
	var provider *embed.Client
	if !*offline {
		provider, err = embed.FromEnv(a.client, *endpoint, *model)
		if err != nil {
			return err
		}
	}
	items, idx, warnings, err := s.Catalogs(ctx, a.client, *filter, provider)
	if err != nil {
		return err
	}
	items = filterItems(items, *kind, "")
	mode := "lexical"
	var vectors map[string][]float32
	var queryVector []float32
	if provider != nil {
		vectors = idx.Vectors[provider.Space()]
		if slices.ContainsFunc(items, func(item registry.Item) bool { return len(vectors[item.Hash()]) > 0 }) {
			embedded, err := provider.Embed(ctx, []string{query}, true)
			switch {
			case err != nil:
				warnings = append(warnings, err.Error())
			case slices.ContainsFunc(items, func(item registry.Item) bool { return len(vectors[item.Hash()]) == len(embedded[0]) }):
				queryVector, mode = embedded[0], "hybrid"
			default:
				warnings = append(warnings, "query embedding dimensions differ from the cached index")
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	results := search.Rank(items, query, queryVector, vectors, *limit)
	if *jsonOut {
		return a.json(struct {
			Query    string          `json:"query"`
			Mode     string          `json:"mode"`
			Results  []search.Result `json:"results"`
			Warnings []string        `json:"warnings,omitempty"`
		}{query, mode, results, warnings})
	}
	a.warnings(warnings)
	fmt.Fprintln(a.out, "Search mode  "+mode)
	if len(results) == 0 {
		_, err := fmt.Fprintln(a.out, "No matches.")
		return err
	}
	table := tabwriter.NewWriter(a.out, 0, 2, 2, ' ', 0)
	fmt.Fprintln(table, "ID\tTYPE\tSCORE\tDESCRIPTION")
	for _, result := range results {
		fmt.Fprintf(table, "%s\t%s\t%.4f\t%s\n", oneLine(result.ID), shortType(result.Type), result.Score, itemLabel(result.Item))
	}
	return table.Flush()
}

func (a app) list(ctx context.Context, args []string) error {
	f, jsonOut := a.flags("list", "swatch list [options]")
	filter := f.String("registry", "", "List only this registry")
	kind := f.String("type", "all", "Item type (ui, block, or all)")
	category := f.String("category", "", "Require an exact category match")
	pos, err := parse(f, args)
	if err != nil {
		return err
	}
	if len(pos) != 0 {
		return fmt.Errorf("list takes no positional arguments")
	}
	if err := validateType(*kind); err != nil {
		return err
	}
	s, err := store.Open()
	if err != nil {
		return err
	}
	items, _, warnings, err := s.Catalogs(ctx, a.client, *filter, nil)
	if err != nil {
		return err
	}
	a.warnings(warnings)
	items = filterItems(items, *kind, *category)
	if *jsonOut {
		return a.json(items)
	}
	if len(items) == 0 {
		_, err := fmt.Fprintln(a.out, "No items.")
		return err
	}
	table := tabwriter.NewWriter(a.out, 0, 2, 2, ' ', 0)
	fmt.Fprintln(table, "ID\tTYPE\tCATEGORIES\tDESCRIPTION")
	for _, item := range items {
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\n", oneLine(item.ID), shortType(item.Type), oneLine(strings.Join(item.Categories, ", ")), itemLabel(item))
	}
	return table.Flush()
}

func (a app) registry(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		_, err := fmt.Fprintln(a.out, "Usage: swatch registry <list|add|remove> [options]\n\nRun swatch registry <command> --help for options.")
		return err
	}
	command := args[0]
	var usage string
	switch command {
	case "list":
		usage = "swatch registry list [options]"
	case "add":
		usage = "swatch registry add <name> <url> [options]"
	case "remove":
		usage = "swatch registry remove <name> [options]"
	default:
		return fmt.Errorf("unknown registry command %q", command)
	}
	f, jsonOut := a.flags(command, usage)
	var template, prefix *string
	if command == "add" {
		template = f.String("item-url", "", "Item URL template containing {name} (defaults to a sibling of the catalog)")
		prefix = f.String("install-prefix", "", "Install target namespace (for example @acme/)")
	}
	pos, err := parse(f, args[1:])
	if err != nil {
		return err
	}
	s, err := store.Open()
	if err != nil {
		return err
	}
	switch command {
	case "list":
		if len(pos) != 0 {
			return fmt.Errorf("registry list takes no positional arguments")
		}
		configs, err := s.Registries()
		if err != nil {
			return err
		}
		if *jsonOut {
			return a.json(configs)
		}
		table := tabwriter.NewWriter(a.out, 0, 2, 2, ' ', 0)
		fmt.Fprintln(table, "NAME\tCATALOG URL")
		for _, config := range configs {
			fmt.Fprintf(table, "%s\t%s\n", config.Name, config.URL)
		}
		return table.Flush()
	case "add":
		if len(pos) != 2 {
			return fmt.Errorf("registry add requires a name and URL")
		}
		config, err := registry.Custom(pos[0], pos[1], *template, *prefix)
		if err != nil {
			return err
		}
		if err := s.Add(ctx, config); err != nil {
			return err
		}
		if *jsonOut {
			return a.json(config)
		}
		_, err = fmt.Fprintf(a.out, "Added registry %s.\n", config.Name)
		return err
	default:
		if len(pos) != 1 {
			return fmt.Errorf("registry remove requires a name")
		}
		name := strings.TrimPrefix(pos[0], "@")
		if err := s.Remove(ctx, name); err != nil {
			return err
		}
		if *jsonOut {
			return a.json(struct {
				Removed string `json:"removed"`
			}{name})
		}
		_, err := fmt.Fprintf(a.out, "Removed registry %s.\n", name)
		return err
	}
}

type itemView struct {
	registry.Item
	ItemURL         string          `json:"item_url"`
	Install         string          `json:"install"`
	Dependencies    []string        `json:"dependencies"`
	DevDependencies []string        `json:"devDependencies,omitempty"`
	Exports         []string        `json:"exports"`
	Files           []registry.File `json:"files,omitempty"`
	Docs            string          `json:"docs,omitempty"`
	DocsMarkdown    string          `json:"docs_markdown,omitempty"`
}

func (a app) show(ctx context.Context, args []string) error {
	f, jsonOut := a.flags("show", "swatch show <id> [options]")
	source := f.Bool("source", false, "Include source files")
	docs := f.Bool("docs", false, "Include documentation links, notes, and available Markdown")
	pos, err := parse(f, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("show requires one item ID")
	}
	filter, name, qualified := strings.Cut(strings.TrimPrefix(pos[0], "@"), "/")
	if !qualified {
		filter, name = "", filter
	}
	if name == "" || strings.Contains(name, "/") || (qualified && filter == "") {
		return fmt.Errorf("invalid item ID %q", pos[0])
	}
	s, err := store.Open()
	if err != nil {
		return err
	}
	items, idx, warnings, err := s.Catalogs(ctx, a.client, filter, nil)
	if err != nil {
		return err
	}
	a.warnings(warnings)
	item, err := resolveItem(items, name)
	if err != nil {
		return err
	}
	config := idx.Catalogs[item.Registry].Registry
	details, err := registry.FetchDetails(ctx, a.client, config, item)
	if err != nil {
		return err
	}
	view := itemView{
		Item: details.Item, ItemURL: config.ItemAddress(item.Name), Install: config.Install(item.Name),
		Dependencies: append([]string{}, details.Dependencies...), DevDependencies: details.DevDependencies, Exports: registry.Exports(details.Files),
	}
	if *source {
		view.Files = details.Files
	}
	if *docs {
		if details.Docs != view.DocsURL {
			view.Docs = details.Docs
		}
		if u, err := url.Parse(view.DocsURL); err == nil && strings.HasSuffix(u.Path, ".md") {
			content, err := registry.Get(ctx, a.client, view.DocsURL)
			if err != nil {
				a.warnings([]string{err.Error()})
			} else {
				view.DocsMarkdown = string(content)
			}
		}
	}
	if *jsonOut {
		return a.json(view)
	}
	fmt.Fprintf(a.out, "%s (%s)\n", view.ID, shortType(view.Type))
	if view.Description != "" {
		fmt.Fprintln(a.out, oneLine(view.Description))
	}
	fmt.Fprintln(a.out, "\nInstall  "+view.Install)
	printList(a.out, "Dependencies", view.Dependencies)
	printList(a.out, "Dev dependencies", view.DevDependencies)
	printList(a.out, "Registry dependencies", view.RegistryDependencies)
	printList(a.out, "Exports", view.Exports)
	if *docs && view.DocsURL != "" {
		fmt.Fprintln(a.out, "\nDocs  "+view.DocsURL)
	}
	if view.Docs != "" {
		fmt.Fprintln(a.out, "\n"+view.Docs)
	}
	if view.DocsMarkdown != "" {
		fmt.Fprintln(a.out, "\n"+view.DocsMarkdown)
	}
	for _, file := range view.Files {
		fmt.Fprintf(a.out, "\n--- %s ---\n%s\n", oneLine(file.Path), file.Content)
	}
	return nil
}

func resolveItem(items []registry.Item, name string) (registry.Item, error) {
	var matches []registry.Item
	for _, item := range items {
		if item.Name == name {
			matches = append(matches, item)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	ids := make([]string, 0, len(matches))
	for _, builtin := range registry.Defaults() {
		for _, item := range matches {
			if item.Registry == builtin.Name {
				return item, nil
			}
		}
	}
	for _, item := range matches {
		ids = append(ids, item.ID)
	}
	if len(ids) != 0 {
		return registry.Item{}, fmt.Errorf("ambiguous item %q; use %s", name, strings.Join(ids, " or "))
	}
	return registry.Item{}, fmt.Errorf("item %q not found", name)
}

func printList(out io.Writer, label string, values []string) {
	if len(values) > 0 {
		fmt.Fprintf(out, "%s  %s\n", label, oneLine(strings.Join(values, ", ")))
	}
}

func shortType(kind string) string { return strings.TrimPrefix(kind, "registry:") }

func validateType(kind string) error {
	switch shortType(kind) {
	case "ui", "block", "all":
		return nil
	default:
		return fmt.Errorf("invalid item type %q (use ui, block, or all)", kind)
	}
}

func filterItems(items []registry.Item, kind, category string) []registry.Item {
	kind = shortType(kind)
	result := make([]registry.Item, 0, len(items))
	for _, item := range items {
		if kind != "all" && kind != shortType(item.Type) {
			continue
		}
		if category != "" && !slices.ContainsFunc(item.Categories, func(value string) bool {
			return strings.EqualFold(category, value)
		}) {
			continue
		}
		result = append(result, item)
	}
	return result
}

func itemLabel(item registry.Item) string {
	if item.Description != "" {
		return oneLine(item.Description)
	}
	return oneLine(item.Title)
}

func oneLine(value string) string { return strings.Join(strings.Fields(value), " ") }

func (a app) warnings(warnings []string) {
	for _, warning := range warnings {
		fmt.Fprintln(a.errOut, "swatch:", warning)
	}
}
