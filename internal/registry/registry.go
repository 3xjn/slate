package registry

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
)

type Registry struct {
	Name          string `json:"name"`
	URL           string `json:"url"`
	ItemURL       string `json:"item_url"`
	InstallPrefix string `json:"install_prefix,omitempty"`
}

func Defaults() []Registry {
	return []Registry{
		{"coss", "https://coss.com/ui/r/registry.json", "https://coss.com/ui/r/{name}.json", "@coss/"},
		{"shadcn", "https://ui.shadcn.com/r/index.json", "https://ui.shadcn.com/r/styles/new-york-v4/{name}.json", ""},
	}
}

var namespace = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
var shellWord = regexp.MustCompile(`^[a-zA-Z0-9_./:@%+=-]+$`)

func Custom(name, address, template, prefix string) (Registry, error) {
	if !namespace.MatchString(name) {
		return Registry{}, fmt.Errorf("invalid registry name %q (use lowercase letters, numbers, hyphens, or underscores)", name)
	}
	index, err := httpURL(address)
	if err != nil {
		return Registry{}, err
	}
	if template == "" {
		item := index.ResolveReference(&url.URL{Path: "{name}.json"})
		template = strings.ReplaceAll(item.String(), "%7Bname%7D", "{name}")
	}
	if !strings.Contains(template, "{name}") {
		return Registry{}, fmt.Errorf("item URL template must contain {name}")
	}
	if _, err := httpURL(strings.ReplaceAll(template, "{name}", "item")); err != nil {
		return Registry{}, err
	}
	if prefix != "" {
		if !shellWord.MatchString(prefix) || strings.HasPrefix(prefix, "-") {
			return Registry{}, fmt.Errorf("install prefix must be a plain install target prefix")
		}
		prefix = strings.TrimRight(prefix, "/") + "/"
	}
	return Registry{name, address, template, prefix}, nil
}

func httpURL(address string) (*url.URL, error) {
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, fmt.Errorf("expected an HTTP or HTTPS URL")
	}
	return u, nil
}

func (r Registry) ItemAddress(name string) string {
	return strings.ReplaceAll(r.ItemURL, "{name}", url.PathEscape(name))
}

func (r Registry) Install(name string) string {
	target := r.InstallPrefix + name
	if target == name && r.Name != "shadcn" {
		target = r.ItemAddress(name)
	}
	if !shellWord.MatchString(target) || strings.HasPrefix(target, "-") {
		target = "'" + strings.ReplaceAll(target, "'", "'\\''") + "'"
	}
	return "npx shadcn@latest add " + target
}

type Item struct {
	ID                   string   `json:"id"`
	Registry             string   `json:"registry"`
	Name                 string   `json:"name"`
	Type                 string   `json:"type"`
	Title                string   `json:"title,omitempty"`
	Description          string   `json:"description,omitempty"`
	Categories           []string `json:"categories,omitempty"`
	Dependencies         []string `json:"dependencies,omitempty"`
	RegistryDependencies []string `json:"registryDependencies,omitempty"`
	DocsURL              string   `json:"docs_url,omitempty"`
}

func (i Item) EmbeddingText() string {
	return fmt.Sprintf("%s (%s) — %s. %s. Categories: %s. Uses: %s.",
		i.ID, i.Type, strings.TrimRight(i.Title, "."), strings.TrimRight(i.Description, "."),
		strings.Join(i.Categories, ", "), strings.Join(i.RegistryDependencies, ", "))
}

func (i Item) Hash() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(i.EmbeddingText())))
}

type File struct {
	Path    string `json:"path"`
	Type    string `json:"type,omitempty"`
	Target  string `json:"target,omitempty"`
	Content string `json:"content"`
}

type Details struct {
	Item
	DevDependencies []string        `json:"devDependencies,omitempty"`
	Docs            string          `json:"docs,omitempty"`
	Files           []File          `json:"files,omitempty"`
	Meta            json.RawMessage `json:"meta"`
}

const cossDocs = "https://coss.com/ui/llms.txt"

// FetchCatalog returns a usable catalog even if its optional documentation index fails.
func FetchCatalog(ctx context.Context, client *http.Client, r Registry) ([]Item, error, error) {
	var items []Item
	visited, active := map[string]bool{}, map[string]bool{}
	names := map[string]bool{}
	var load func(string) error
	load = func(address string) error {
		if active[address] {
			return fmt.Errorf("registry include cycle at %s", address)
		}
		if visited[address] {
			return nil
		}
		active[address] = true
		defer delete(active, address)
		body, err := Get(ctx, client, address)
		if err != nil {
			return err
		}
		catalog, err := parseCatalog(body)
		if err != nil {
			return fmt.Errorf("parse %s: %w", address, err)
		}
		for _, entry := range catalog.Items {
			if names[entry.Name] {
				return fmt.Errorf("duplicate registry item %q", entry.Name)
			}
			names[entry.Name] = true
			entry.Registry = r.Name
			entry.ID = "@" + r.Name + "/" + entry.Name
			if entry.Title == "" {
				entry.Title = displayTitle(entry.Name)
			}
			entry.DocsURL = entry.docURL()
			items = append(items, entry.Item)
		}
		base, _ := url.Parse(address)
		for _, include := range catalog.Include {
			ref, err := url.Parse(include)
			if err != nil || ref.Host != "" || ref.Scheme != "" || strings.HasPrefix(ref.Path, "/") || path.Base(ref.Path) != "registry.json" {
				return fmt.Errorf("invalid registry include %q", include)
			}
			if err := load(base.ResolveReference(ref).String()); err != nil {
				return err
			}
		}
		visited[address] = true
		return nil
	}
	if err := load(r.URL); err != nil {
		return nil, nil, err
	}
	if r.Name == "coss" {
		body, err := Get(ctx, client, cossDocs)
		if err != nil {
			return items, err, nil
		}
		enrich(items, string(body))
	}
	return items, nil, nil
}

type catalog struct {
	Items   []Details `json:"items"`
	Include []string  `json:"include"`
}

func parseCatalog(body []byte) (catalog, error) {
	var result catalog
	body = bytes.TrimSpace(body)
	if bytes.HasPrefix(body, []byte("[")) {
		if err := json.Unmarshal(body, &result.Items); err != nil {
			return result, err
		}
	} else if err := json.Unmarshal(body, &result); err != nil {
		return result, err
	}
	if result.Items == nil && result.Include == nil {
		return result, fmt.Errorf("expected an item array or a registry with items or includes")
	}
	for _, item := range result.Items {
		if item.Name == "" || strings.ContainsAny(item.Name, "/\\") || item.Name == "." || item.Name == ".." ||
			!strings.HasPrefix(item.Type, "registry:") {
			return result, fmt.Errorf("invalid registry item %q with type %q", item.Name, item.Type)
		}
	}
	return result, nil
}

func displayTitle(name string) string {
	return strings.ReplaceAll(strings.ReplaceAll(name, "-", " "), "_", " ")
}

func (d Details) docURL() string {
	var meta struct {
		Links struct {
			Radix struct{ Docs string } `json:"radix"`
			Base  struct{ Docs string } `json:"base"`
		} `json:"links"`
	}
	_ = json.Unmarshal(d.Meta, &meta)
	candidates := []string{d.DocsURL, meta.Links.Radix.Docs, meta.Links.Base.Docs, d.Docs}
	for _, candidate := range candidates {
		if _, err := httpURL(candidate); err == nil {
			return candidate
		}
	}
	return ""
}

var docLine = regexp.MustCompile(`^\s*-\s+\[([^\]]+)\]\(([^)]+)\)(?::\s*(.*))?$`)

func enrich(items []Item, docs string) {
	byName := map[string][]string{}
	for line := range strings.SplitSeq(docs, "\n") {
		match := docLine.FindStringSubmatch(strings.TrimSpace(line))
		if match == nil {
			continue
		}
		u, err := httpURL(match[2])
		if err != nil {
			continue
		}
		if strings.HasPrefix(u.Path, "/ui/docs/components/") {
			slug := strings.TrimSuffix(path.Base(u.Path), ".md")
			byName[slug] = match
		}
		if u.Path == "/ui/docs/chat.md" {
			byName["chat"] = match
		}
	}
	for n := range items {
		item := &items[n]
		doc := byName[item.Name]
		if item.Type != "registry:ui" || doc == nil {
			continue
		}
		item.DocsURL = doc[2]
		if item.Description == "" {
			item.Description = doc[3]
		}
		if item.Title == displayTitle(item.Name) && item.Name != "chat" {
			item.Title = doc[1]
		}
	}
}

func FetchDetails(ctx context.Context, client *http.Client, r Registry, item Item) (Details, error) {
	address := r.ItemAddress(item.Name)
	body, err := Get(ctx, client, address)
	if err != nil {
		return Details{}, err
	}
	var details Details
	if err := json.Unmarshal(body, &details); err != nil {
		return Details{}, fmt.Errorf("parse item %s: %w", item.ID, err)
	}
	if details.Name != item.Name {
		return Details{}, fmt.Errorf("expected item %q, received %q", item.Name, details.Name)
	}
	if details.Title != "" {
		item.Title = details.Title
	}
	if details.Description != "" {
		item.Description = details.Description
	}
	if len(details.Categories) > 0 {
		item.Categories = details.Categories
	}
	if details.RegistryDependencies != nil {
		item.RegistryDependencies = details.RegistryDependencies
	}
	if details.Dependencies != nil {
		item.Dependencies = details.Dependencies
	}
	if docs := details.docURL(); docs != "" && item.DocsURL == "" {
		item.DocsURL = docs
	}
	details.Item = item
	return details, nil
}

func Get(ctx context.Context, client *http.Client, address string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", address, resp.Status)
	}
	const max = 32 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if len(body) > max {
		return nil, fmt.Errorf("response exceeds %d bytes", max)
	}
	return body, err
}

func Sort(items []Item) {
	slices.SortFunc(items, func(a, b Item) int { return strings.Compare(a.ID, b.ID) })
}
