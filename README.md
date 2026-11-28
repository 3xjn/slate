# swatch

<img src="assets/icon.png" width="112" alt="Three overlapping color swatches">

Search Coss UI particles, shadcn/ui components, and custom shadcn registries from your terminal.

## Quick start

Install with Go 1.25 or later from this checkout. Put your Go binary directory on `PATH` (`GOBIN` or `GOPATH/bin`).

```sh
go install ./cmd/swatch
swatch search "search bar with grouped autocomplete suggestions"
swatch show @coss/autocomplete --docs
```

`search` fetches missing catalogs on first use. It combines field-weighted keyword matching with UI synonyms and, when matching vectors are cached, semantic similarity. Set `GEMINI_API_KEY` for Gemini or `OPENAI_API_KEY` for OpenAI, then run `swatch sync` to build the semantic index. Gemini takes precedence when both keys are set. Hosted embedding providers receive item metadata during sync and the query text during hybrid search.

```sh
swatch sync --json
swatch search "floating map layer toggle toolbar" --type block --limit 5 --json
swatch search "conversation thread" --offline
swatch list --registry coss --type block --category autocomplete
swatch show @shadcn/chart --source --json
```

Use `--offline` for lexical search from a populated cache, or `swatch sync --no-embed` to populate catalogs without embedding requests. A missing catalog still needs an initial fetch. Search JSON reports `mode` as `hybrid` or `lexical`. Sync reuses unchanged item vectors for the selected model, so the first embedding pass generally takes the longest.

`show` accepts `@registry/name`, `registry/name`, or a bare name. Bare names prefer Coss and then shadcn when names overlap. It fetches item details and lists the install command, dependencies, and exported symbols. `--source` includes the files, and `--docs` includes documentation links, notes, and available Markdown.

## Custom registries and local embeddings

```sh
swatch registry add acme https://example.com/r/registry.json
swatch sync --registry acme
swatch registry list --json
swatch registry remove acme
```

By default, item endpoints are resolved alongside the catalog as `{name}.json` and the install command uses the item URL. Override the endpoint with `--item-url 'https://example.com/items/{name}.json'` or the install target with `--install-prefix @acme/` if the namespace is configured in your project.

For an OpenAI-compatible server, pass `--embed-url` and `--embed-model` to both `sync` and `search`, or set `SWATCH_EMBED_URL` and `SWATCH_EMBED_MODEL`. For example, with an Ollama server running the `nomic-embed-text` model:

```sh
swatch sync --embed-url http://localhost:11434/v1 --embed-model nomic-embed-text
swatch search "notification banner" --embed-url http://localhost:11434/v1 --embed-model nomic-embed-text
```

Set `SWATCH_EMBED_API_KEY` if your endpoint requires a bearer token. Swatch stores the index and custom registry configuration under `%LOCALAPPDATA%\swatch` on Windows, or in your user cache and config directories on macOS and Linux. `SWATCH_CACHE_DIR` overrides both locations.

Run `swatch <command> --help` for options. All commands support compact `--json` output.
