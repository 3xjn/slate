# slate

<img src="assets/icon.png" width="112" alt="Layered dark slate tiles">

Search Coss UI particles, shadcn/ui components, and custom shadcn registries from your terminal.

## Quick start

Install with Go 1.25 or later from this checkout. Put your Go binary directory on `PATH` (`GOBIN` or `GOPATH/bin`).

```sh
go install ./cmd/slate
slate search "search bar with grouped autocomplete suggestions"
slate show @coss/autocomplete --docs
```

`search` fetches missing catalogs on first use. It combines field-weighted keyword matching with UI synonyms and, when matching vectors are cached, semantic similarity. Set `GEMINI_API_KEY` for Gemini or `OPENAI_API_KEY` for OpenAI, then run `slate sync` to build the semantic index. Gemini takes precedence when both keys are set. Hosted embedding providers receive item metadata during sync and the query text during hybrid search.

```sh
slate sync --json
slate search "floating map layer toggle toolbar" --type block --limit 5 --json
slate search "conversation thread" --offline
slate list --registry coss --type block --category autocomplete
slate show @shadcn/chart --source --json
```

Use `--offline` for lexical search from a populated cache, or `slate sync --no-embed` to populate catalogs without embedding requests. A missing catalog still needs an initial fetch. Search JSON reports `mode` as `hybrid` or `lexical`. Sync reuses unchanged item vectors for the selected model, so the first embedding pass generally takes the longest.

`show` accepts `@registry/name`, `registry/name`, or a bare name. Bare names prefer Coss and then shadcn when names overlap. It fetches item details and lists the install command, dependencies, and exported symbols. `--source` includes the files, and `--docs` includes documentation links, notes, and available Markdown.

## Custom registries and local embeddings

```sh
slate registry add acme https://example.com/r/registry.json
slate sync --registry acme
slate registry list --json
slate registry remove acme
```

By default, item endpoints are resolved alongside the catalog as `{name}.json` and the install command uses the item URL. Override the endpoint with `--item-url 'https://example.com/items/{name}.json'` or the install target with `--install-prefix @acme/` if the namespace is configured in your project.

For an OpenAI-compatible server, pass `--embed-url` and `--embed-model` to both `sync` and `search`, or set `SLATE_EMBED_URL` and `SLATE_EMBED_MODEL`. For example, with an Ollama server running the `nomic-embed-text` model:

```sh
slate sync --embed-url http://localhost:11434/v1 --embed-model nomic-embed-text
slate search "notification banner" --embed-url http://localhost:11434/v1 --embed-model nomic-embed-text
```

Set `SLATE_EMBED_API_KEY` if your endpoint requires a bearer token. Slate stores the index and custom registry configuration under `%LOCALAPPDATA%\slate` on Windows, or in your user cache and config directories on macOS and Linux. `SLATE_CACHE_DIR` overrides both locations.

Run `slate <command> --help` for options. All commands support compact `--json` output.
