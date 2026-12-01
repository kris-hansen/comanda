# Knowledge Graphs

Comanda can turn a codebase index into a knowledge graph and store it in the
semantic memory database, inspired by [Graphify](https://github.com/Graphify-Labs/graphify).

The pipeline:

```
comanda index capture  →  outline (components, packages, files, symbols)
comanda graph build    →  typed nodes + edges in .comanda/memory/<index>.db
comanda graph query    →  traverse instead of grep
```

## Graph model

- **Nodes** — `component`, `package`, `file`, `type`, `function`, `concept`
  (concepts come only from the optional AI pass), Markdown `document`,
  `section`, `block`, and `external_resource` nodes, and the database kinds
  (`schema`, `table`, `column`) described below.
- **Edges** — `contains`, `belongs_to`, `imports`, `defines` (structural),
  `uses`, `references` (semantic), `links_to` (precise document links),
  `guides`, and the declared document relations `related_to`, `supersedes`,
  `depends_on`, and `describes`.
- **Confidence** — every edge is tagged `extracted` (explicit in the source:
  imports, declarations, component roots, AST links, or frontmatter) or
  `inferred` (symbol-name resolution, directory-scoped guidance, or the AI
  pass). You always know what was read vs. guessed.
- **Provenance** — nodes can carry content, JSON properties, and source line
  spans. A separate evidence collection retains multiple cited passages for a
  deduplicated edge, including extractor and parser versions. Full JSON exports
  include these fields additively.

## Markdown documents and layered guidance

Markdown files are parsed with a CommonMark/GFM AST rather than regular
expressions, so documentation and agent-context files are first-class graph
citizens:

- **Documents and sections** — every scanned `.md`/`.markdown` file becomes a
  `document` node (same stable `file:<path>` ID). ATX and Setext headings form
  a nested `section` hierarchy with duplicate-safe anchors, body text, heading
  paths, content hashes, and source lines. Oversized sections are split into
  bounded `block` nodes. Section and block bodies participate in graph FTS and
  memory recall, and query/explain output includes their content and citations.
- **Frontmatter** — YAML `id`, `title`, `role`/`type`, `aliases`, and `tags`
  set document metadata; unknown fields remain JSON properties. Declared
  `related_to`, `supersedes`, `depends_on`, `describes`, and `guides` targets
  become extracted edges after validation against the versioned document
  ontology. Ambiguous or invalid targets produce diagnostics rather than
  arbitrary links.
- **Links** — relative Markdown links resolve only by path, while wiki links
  resolve by unique basename, document ID, or alias. Anchors target section
  nodes, source-file links target code file nodes, and external URLs become
  external-resource nodes. Unresolved and ambiguous links are reported without
  silently selecting a same-named file elsewhere.
- **`guides` edges** — recognized agent-instruction files (`AGENTS.md`,
  `CLAUDE.md`, `.cursorrules`, copilot instructions, and friends) guide the
  packages and components rooted at or below their own directory. These
  directory-derived edges are `inferred`; explicit frontmatter guidance is
  `extracted`. READMEs, changelogs, and other general documentation remain
  searchable but do not become repository-wide instruction hubs.
- **Annotation layers** — graph annotations carry a `source`: `human`
  (authored in the visualizer or API, surviving rebuilds as before) or `file`
  (derived from instruction-file sections at build time, attached to the
  document node and to the nodes it guides). File-derived annotations are
  pruned and re-derived on each rebuild so edited docs never leave stale
  guidance; human annotations are never touched.

## Building

```bash
# One shot: index + graph
comanda index capture -n myproject --graph

# Or later, from the registered index
comanda graph build myproject
comanda graph build myproject --enhance          # add AI-inferred concepts/edges
comanda graph update myproject                   # rebuild from a fresh scan

# From the project root or any subdirectory (including .comanda)
comanda index update
comanda graph build
comanda graph update
```

For an LLM-informed graph, run `comanda index capture --enhance` (or
`comanda index update --enhance`) before `comanda graph build --enhance`.
The index analysis now includes an evidenced **Graph Prep** section describing
code, database, and guidance relationships. The graph enhancement pass reads
that section as context, but only adds inferred relationships between actual
graph nodes. Without these flags, extraction remains local and deterministic.
The graph build reuses cached symbols for unchanged files, and cache entries
include the adapter's extractor version so parser upgrades invalidate stale
structure. Component containment looks up files by path prefix rather than
scanning every file for every component. `index capture --graph` and changed
`index update --graph` runs pass their completed index scan directly to graph
construction instead of scanning the repository twice.

Each successful build writes `<graph-db>.graph-build.json` beside the selected
database. The report contains the ontology version, node/edge/evidence counts,
and machine-readable parse, link-resolution, and relation diagnostics.

In `comanda graph visualize`, choose a one-, two-, or three-hop focused view
from the inspector. Deeper views are bounded; a truncated status means there
are more relationships to page through with **Expand neighbors**.

Unnamed index and graph commands select the nearest registered project root.
Nested registered projects take precedence over their parents. If multiple
indexes share that nearest root, specify the exact registered name from
`comanda index list`. Explicit names remain valid from any directory.

`comanda graph list` shows built graphs with node/edge counts and database paths
across registered indexes; indexes without graphs are omitted. Use `--json` for
machine-readable output, `-n <namespace>` to filter, or `--db <path>` to list all
graphs in a custom database. Custom database locations are not registered
automatically, so they require `--db` when listing or querying.

`--graph` also works on `comanda index update`. Encrypted indexes are skipped
(graph data is plain SQLite). The graph is rebuilt deterministically on each
run — nodes and edges have stable IDs, so rebuilds upsert in place and stale
nodes from deleted files are removed.

Index updates automatically refresh an existing graph in the project's memory database,
including updates with no source changes. Use `--graph` to create a graph when
one does not exist. Graphs built with a custom `graph --db` path still require an
explicit `graph update --db <path>`.

## Shared Index Structure

The indexer produces two views from one scan: bounded markdown for LLM context
and complete structural metadata for graph construction. `--max-files` limits
the markdown file selection; graph extraction covers every source/config file
included by the adapters and ignore rules. Source extraction and update hashes
read complete files, so declarations after 32 KB and changes after 1 MB are no
longer silently missed.

The existing `.meta.json` sidecar retains its original fields and adds a schema
version, repository root, per-file language, package identity, and extracted
symbols. Old markdown indexes remain readable. The next `index update`
automatically regenerates legacy metadata, even with no source changes; no
recapture or `--full` is required. Subsequent updates reuse content-validated
symbols for unchanged files and rebuild component information. Encrypted indexes
omit source-derived symbols from the plaintext sidecar.

Go package identities use the nearest `go.mod`, including nested modules, so
same-named packages stay distinct and external imports are not linked to a local
package merely because their last path segment matches. Go declarations retain
complete signatures, field types, interface methods, and documentation. Receiver
types link to their methods across files. Root components contain their files,
and duplicate component names are distinguished by root. Existing file, type,
and function IDs are preserved; package IDs with resolved module paths become
qualified on rebuild. Parser plugins configured for an index also run in graph
builds. Other languages continue to use their existing adapters, and name-based
type references remain marked `inferred`.

Workflow indexing on the HTTP server is confined to the selected registered
project, or to the configured data directory when no project is selected.
An omitted `codebase_index.root` selects that same approved root. The
`/yaml/process` endpoint accepts the same `?project=<registered-name>` selection
as `/process`; `runtimeDir` does not grant access to additional source trees.
Preflight and nested workflows apply the same rules. CLI indexing continues to
accept an explicitly chosen repository anywhere the local user can access.
Go module reads are confined to the index root, including symlink resolution;
an escaping module symlink fails the scan instead of reading outside the tree.

The graph lives in the project's semantic memory database,
`.comanda/memory/<index-name>.db`, in `graph_nodes` / `graph_edges` tables.
Every node is additionally mirrored as a `graph_node` memory record, so
`comanda memory search` and workflow recall see graph concepts.

## Querying

```bash
comanda graph explain Store                  # node + connections, confidence-tagged
comanda graph path main Store                # BFS shortest connection
comanda graph query "what uses the store?"   # scoped subgraph for a question
comanda graph stats                          # counts by kind + hub nodes
comanda graph export -o graph.json           # graphify-style JSON
```

`-n <namespace>` selects a graph (default: the index registered for the
current directory or its nearest registered ancestor); `--db <path>` points at a specific database.
`explain`, `path`, and `query` accept `--json`.

## Workflow recall

No new step type is needed — graph nodes are memory records:

```yaml
review:
  input: STDIN
  model: openai-codex
  memory:
    namespace: myproject
    recall:
      query: input
      types: [graph_node, decision]
      limit: 8
  action: "Review this change; cite relevant graph node IDs."
  output: STDOUT
```

## PostgreSQL schema support

`.sql` files containing PostgreSQL DDL are recognized automatically during
`comanda index capture` — no parser plugin manifest is required. A built-in
adapter reads `CREATE SCHEMA`, `CREATE TABLE`, and
`ALTER TABLE ... ADD CONSTRAINT` statements and emits the same
[parser semantic graph](../../examples/codebase-index/README.md#optional-parser-semantic-graph)
contract used by external parser plugins, so it flows through the existing
graph builder, storage, export, and visualizer unchanged.

Extracted for each schema file:

- **Schemas/namespaces** — only when explicitly present, either a
  `CREATE SCHEMA` statement or a schema-qualified name (`app.orders`).
  Unqualified tables default internally to `public` for stable IDs, but no
  `public` schema node is invented. Tables without a schema parent are linked
  directly to their component (`component --contains--> table`) so
  schema-less DDL is still reachable from component-scoped database views;
  schema-qualified tables stay behind their schema node.
- **Tables** — one `table` node per schema-qualified table, deduplicated by
  qualified name across every scanned file (a table created in one migration
  and referenced from another resolves to the same node).
- **Columns** — one `column` node per table column, with normalized SQL type,
  nullability, and default expression (when present) in its summary.
- **Primary keys, unique constraints** — inline (`id serial primary key`),
  table-level (`CONSTRAINT ... PRIMARY KEY (...)`), and `ALTER TABLE ... ADD
  CONSTRAINT` / `ADD PRIMARY KEY` / `ADD UNIQUE` forms, including composite
  keys (one edge per column).
- **Foreign keys** — inline column references, table-level
  `FOREIGN KEY (...) REFERENCES ...`, and `ALTER TABLE ... ADD CONSTRAINT ...
  FOREIGN KEY` forms, as both a table-level edge and, when the referenced
  columns are named explicitly, a column-level edge.

Node kinds: `schema`, `table`, `column` (in addition to the existing
`component`/`package`/`file`/`type`/`function`/`concept`). Edge kinds:
`contains` (schema→table, table→column), `primary_key` and `unique`
(table→column), `foreign_key` (table→table), and `references`
(column→column). Every edge is tagged `extracted`, since these relationships
are read directly from the DDL rather than inferred.

A foreign key referencing a table that is not itself defined anywhere in the
scan (an external or not-yet-indexed table) still resolves safely: a
lightweight placeholder node is created for it rather than dropping the edge
or failing the scan. Every entity and edge carries `path:line` evidence back
to the originating statement. Quoted identifiers (`"MixedCase"`) preserve
their exact case; unquoted identifiers fold to lowercase, matching Postgres.
Ordinary DML, views, functions, indexes, and any DDL form the reader does not
recognize are conservatively skipped — they never fail extraction.

## Design notes and limits

- Symbol extraction reuses the built-in codebaseindex language adapters
  (Go/Python/Ruby/C#/TypeScript/Flutter/Java) — no tree-sitter dependency. Edge
  precision is lower than AST-based tools; the `inferred` tag makes that
  explicit, and only type names defined exactly once in the scan participate
  in inferred `uses` resolution.
- Storage adds `graph_nodes` / `graph_edges` tables (plus a node FTS index) to
  the existing semantic memory SQLite database — no new dependencies.
- Hub ranking (`graph stats`) is computed at query time. Community detection,
  HTML visualization, MCP serving, and a dedicated `knowledge_graph.use`
  workflow step type are deliberately out of scope for v1.

### Viewer layers and Markdown reading

The viewer opens in **All / mixed**. Select **Code**, **Database**, or
**Guidance** to change both the map and the search scope. Guidance covers
indexed Markdown documents, not just agent instruction files. Open a document
or a matching section and choose **Read Markdown** to see the full rendered
document. Rebuild older graphs to populate the full-document snapshots.
