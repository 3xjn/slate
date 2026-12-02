<div align="center">
  <img src="assets/icon.png" width="72" alt="slate icon" />
  <h1>slate</h1>
  <p>Semantic and lexical CLI search for <a href="https://coss.com/ui">Coss UI</a>, <a href="https://ui.shadcn.com">shadcn/ui</a>, and custom component registries.</p>
</div>

Slate combines a small local static embedding model (`potion-base-8M`, cached automatically on first sync or search) with BM25 for offline hybrid search with zero API keys.

## Install

Requires Go 1.25+.

```sh
go install github.com/3xjn/slate/cmd/slate@latest
```

## Quick start

```sh
# Search by intent (downloads catalogs and the model on first run)
slate search "search bar with grouped autocomplete suggestions"
slate search "floating map layer toggle toolbar" --type block --limit 5 --json

# Inspect exports, dependencies, install command, docs, or source
slate show @coss/autocomplete
slate show @coss/autocomplete --docs
slate show @shadcn/chart --source --json
```

## Commands

| Command | Description |
| :--- | :--- |
| `slate search <query>` | Hybrid search (`--limit`, `--registry`, `--type ui\|block`) |
| `slate show <id>` | Show install command, dependencies, and exported React symbols (`--docs`, `--source`, `--json`) |
| `slate sync` | Refresh catalogs and cache local embeddings (`--registry`, `--no-embed`) |
| `slate list` | Browse indexed items (`--registry`, `--type`, `--category`, `--json`) |
| `slate registry` | Manage custom shadcn-compatible registries (`list`, `add`, `remove`) |

Use `--offline` for lexical search of cached catalogs only and `--no-embed` to sync catalogs without downloading or loading the model. Every command supports `--help` and compact `--json` output.

## Custom registries

Add any shadcn-compatible `registry.json` catalog:

```sh
slate registry add acme https://example.com/r/registry.json
slate sync --registry acme
```

Override item endpoints with `--item-url 'https://example.com/items/{name}.json'` or namespace prefixes with `--install-prefix @acme/`.

Cache and config live under `%LOCALAPPDATA%\slate` on Windows (or your user cache/config directory on macOS/Linux) and can be overridden with `SLATE_CACHE_DIR`.
