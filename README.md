<div align="center">
  <img src="assets/icon.png" width="72" alt="slate icon" />
  <h1>slate</h1>
  <p>Semantic and lexical CLI search for <a href="https://coss.com/ui">Coss UI</a>, <a href="https://ui.shadcn.com">shadcn/ui</a>, and custom component registries.</p>
</div>

Designed for both humans and coding agents—find matching primitives and composed patterns by intent, inspect exported symbols and docs, and get the exact install command without guessing.

## Install

Requires Go 1.25+:

```sh
go install github.com/3xjn/slate/cmd/slate@latest
```

## Quick start

```sh
# Search by intent (auto-syncs catalogs on first run)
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
| `slate search <query>` | Hybrid semantic + lexical search (`--limit`, `--registry`, `--type ui\|block`, `--offline`, `--json`) |
| `slate show <id>` | Show install command, dependencies, and exported React symbols (`--docs`, `--source`, `--json`) |
| `slate sync` | Refresh registry catalogs and cache embeddings (`--registry`, `--no-embed`, `--json`) |
| `slate list` | Browse indexed items (`--registry`, `--type`, `--category`, `--json`) |
| `slate registry` | Manage custom shadcn-compatible registries (`list`, `add`, `remove`) |

Every command supports `--help` and compact `--json` output.

## Semantic search (optional)

`slate` works offline out of the box with BM25 + UI synonym search (`mode: "lexical"`). For hybrid vector + keyword search (`mode: "hybrid"`), configure any embedding provider and run `slate sync`:

| Provider | Configuration |
| :--- | :--- |
| **Gemini** *(default when set)* | `GEMINI_API_KEY` (`gemini-embedding-001`) |
| **OpenAI** | `OPENAI_API_KEY` (`text-embedding-3-small`) |
| **Local / OpenAI-compatible** | `SLATE_EMBED_URL` + `SLATE_EMBED_MODEL` (optional `SLATE_EMBED_API_KEY`) |

```sh
# Example: local Ollama embeddings
slate sync --embed-url http://localhost:11434/v1 --embed-model nomic-embed-text
slate search "notification banner" --embed-url http://localhost:11434/v1 --embed-model nomic-embed-text
```

Pass `--offline` to `search` (or `--no-embed` to `sync`) to skip embedding calls.

## Custom registries

Add any shadcn-compatible `registry.json` catalog:

```sh
slate registry add acme https://example.com/r/registry.json
slate sync --registry acme
```

Override item endpoints with `--item-url 'https://example.com/items/{name}.json'` or namespace prefixes with `--install-prefix @acme/`.

Cache and config live under `%LOCALAPPDATA%\slate` on Windows (or your user cache/config directory on macOS/Linux) and can be overridden with `SLATE_CACHE_DIR`.
