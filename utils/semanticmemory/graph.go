package semanticmemory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Graph node kinds.
const (
	GraphNodeComponent        = "component"
	GraphNodePackage          = "package"
	GraphNodeFile             = "file"
	GraphNodeType             = "type"
	GraphNodeFunction         = "function"
	GraphNodeConcept          = "concept"
	GraphNodeDocument         = "document"
	GraphNodeSection          = "section"
	GraphNodeBlock            = "block"
	GraphNodeExternalResource = "external_resource"
)

// Graph edge kinds.
const (
	GraphEdgeContains   = "contains"
	GraphEdgeBelongsTo  = "belongs_to"
	GraphEdgeImports    = "imports"
	GraphEdgeDefines    = "defines"
	GraphEdgeUses       = "uses"
	GraphEdgeReference  = "references"
	GraphEdgeGuides     = "guides"
	GraphEdgeLinksTo    = "links_to"
	GraphEdgeMentions   = "mentions"
	GraphEdgeDescribes  = "describes"
	GraphEdgeSupersedes = "supersedes"
	GraphEdgeDependsOn  = "depends_on"
	GraphEdgeRelatedTo  = "related_to"
	GraphEdgeDocuments  = "documents"
)

// Graph annotation sources: human notes are written through the API, file
// notes are derived from agent-context documents during a graph build.
const (
	GraphAnnotationHuman = "human"
	GraphAnnotationFile  = "file"
)

// Graph edge confidence tags: extracted edges are explicit in the source,
// inferred edges come from name resolution or an LLM pass.
const (
	GraphConfidenceExtracted = "extracted"
	GraphConfidenceInferred  = "inferred"
)

// graphMirrorRecordPrefix is the ID prefix for memory records that mirror
// graph nodes into the FTS search path.
const graphMirrorRecordPrefix = "gnode_"

const graphAnnotationRecordPrefix = "gannotation_"

// graphMirrorSourceRef marks mirrored records so they can be cleaned up with
// the graph namespace that produced them.
func graphMirrorSourceRef(namespace string) string { return "graph/" + namespace }
func graphAnnotationSourceRef(namespace, nodeID string) string {
	return "graph-annotation/" + namespace + "/" + nodeID
}

// GraphSummary describes a namespace with stored graph nodes.
type GraphSummary struct {
	Namespace string `json:"namespace"`
	Nodes     int    `json:"nodes"`
	Edges     int    `json:"edges"`
}

// GraphSummaries counts available graphs without loading their nodes or edges.
func (s *Store) GraphSummaries(ctx context.Context) ([]GraphSummary, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT n.namespace, n.nodes, COALESCE(e.edges, 0)
        FROM (SELECT namespace, COUNT(*) AS nodes FROM graph_nodes GROUP BY namespace) n
        LEFT JOIN (SELECT namespace, COUNT(*) AS edges FROM graph_edges GROUP BY namespace) e
        ON e.namespace = n.namespace ORDER BY n.namespace`)
	if err != nil {
		return nil, fmt.Errorf("query graph summaries: %w", err)
	}
	defer rows.Close()
	summaries := make([]GraphSummary, 0)
	for rows.Next() {
		var summary GraphSummary
		if err := rows.Scan(&summary.Namespace, &summary.Nodes, &summary.Edges); err != nil {
			return nil, err
		}
		summaries = append(summaries, summary)
	}
	return summaries, rows.Err()
}

// GraphNode is one vertex in a knowledge graph stored alongside durable memory.
type GraphNode struct {
	ID         string
	Namespace  string
	Kind       string
	Name       string
	Path       string
	Package    string
	Summary    string
	Content    string
	Properties string
	StartLine  int
	EndLine    int
	Degree     int
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// GraphEdge is one typed, confidence-tagged connection between two nodes.
type GraphEdge struct {
	ID         string
	Namespace  string
	SourceID   string
	TargetID   string
	Kind       string
	Confidence string
	Evidence   string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// GraphEvidence preserves one independently cited source passage for an edge.
type GraphEvidence struct {
	ID            string    `json:"id"`
	Namespace     string    `json:"namespace"`
	EdgeID        string    `json:"edge_id"`
	SourcePath    string    `json:"source_path"`
	StartLine     int       `json:"start_line,omitempty"`
	EndLine       int       `json:"end_line,omitempty"`
	Quote         string    `json:"quote,omitempty"`
	Extractor     string    `json:"extractor"`
	ParserVersion string    `json:"parser_version"`
	CreatedAt     time.Time `json:"created_at"`
}

// GraphAnnotation is durable guidance attached to a graph node. Annotations
// intentionally survive graph rebuilds so a fresh scan never discards a
// maintainer's direction to agents. Source distinguishes the layers: human
// notes written through the API versus file notes derived from agent-context
// documents (SourcePath) on each build.
type GraphAnnotation struct {
	ID         string    `json:"id"`
	Namespace  string    `json:"namespace"`
	NodeID     string    `json:"node_id"`
	Content    string    `json:"content"`
	Source     string    `json:"source"`
	SourcePath string    `json:"source_path"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

var graphMigrateStatements = []string{
	`CREATE TABLE IF NOT EXISTS graph_nodes (
        id TEXT PRIMARY KEY,
        namespace TEXT NOT NULL,
        kind TEXT NOT NULL,
        name TEXT NOT NULL,
        path TEXT NOT NULL DEFAULT '',
        package TEXT NOT NULL DEFAULT '',
        summary TEXT NOT NULL DEFAULT '',
        content TEXT NOT NULL DEFAULT '',
        properties TEXT NOT NULL DEFAULT '{}',
        start_line INTEGER NOT NULL DEFAULT 0,
        end_line INTEGER NOT NULL DEFAULT 0,
        degree INTEGER NOT NULL DEFAULT 0,
        created_at TEXT NOT NULL,
        updated_at TEXT NOT NULL
    )`,
	`CREATE INDEX IF NOT EXISTS idx_graph_nodes_namespace_name ON graph_nodes(namespace, name)`,
	`CREATE VIRTUAL TABLE IF NOT EXISTS graph_nodes_fts USING fts5(
        id UNINDEXED,
        namespace UNINDEXED,
        name,
        summary,
        content,
        tokenize='unicode61'
    )`,
	`CREATE TABLE IF NOT EXISTS graph_edges (
        id TEXT PRIMARY KEY,
        namespace TEXT NOT NULL,
        source_id TEXT NOT NULL,
        target_id TEXT NOT NULL,
        kind TEXT NOT NULL,
        confidence TEXT NOT NULL DEFAULT 'extracted',
        evidence TEXT NOT NULL DEFAULT '',
        created_at TEXT NOT NULL,
        updated_at TEXT NOT NULL
    )`,
	`CREATE INDEX IF NOT EXISTS idx_graph_edges_namespace_source ON graph_edges(namespace, source_id)`,
	`CREATE INDEX IF NOT EXISTS idx_graph_edges_namespace_target ON graph_edges(namespace, target_id)`,
	`CREATE TABLE IF NOT EXISTS graph_evidence (
        id TEXT PRIMARY KEY,
        namespace TEXT NOT NULL,
        edge_id TEXT NOT NULL,
        source_path TEXT NOT NULL DEFAULT '',
        start_line INTEGER NOT NULL DEFAULT 0,
        end_line INTEGER NOT NULL DEFAULT 0,
        quote TEXT NOT NULL DEFAULT '',
        extractor TEXT NOT NULL,
        parser_version TEXT NOT NULL DEFAULT '',
        created_at TEXT NOT NULL
    )`,
	`CREATE INDEX IF NOT EXISTS idx_graph_evidence_namespace_edge ON graph_evidence(namespace, edge_id)`,
	`CREATE TABLE IF NOT EXISTS graph_annotations (
        id TEXT PRIMARY KEY,
        namespace TEXT NOT NULL,
        node_id TEXT NOT NULL,
        content TEXT NOT NULL,
        source TEXT NOT NULL DEFAULT 'human',
        source_path TEXT NOT NULL DEFAULT '',
        created_at TEXT NOT NULL,
        updated_at TEXT NOT NULL
    )`,
	`CREATE INDEX IF NOT EXISTS idx_graph_annotations_namespace_node ON graph_annotations(namespace, node_id, updated_at DESC)`,
}

// migrateGraphAnnotationColumns upgrades pre-layering graph_annotations tables.
// The CREATE statement above only reaches fresh databases, so existing stores
// gain the annotation-layer columns through ALTER TABLE, guarded by a PRAGMA
// inspection to keep repeated opens idempotent.
func (s *Store) migrateGraphAnnotationColumns(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `PRAGMA table_info(graph_annotations)`)
	if err != nil {
		return fmt.Errorf("inspect graph annotations schema: %w", err)
	}
	columns := make(map[string]bool)
	for rows.Next() {
		var cid int
		var name, columnType string
		var notNull int
		var defaultValue any
		var pk int
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &pk); err != nil {
			rows.Close()
			return fmt.Errorf("inspect graph annotations schema: %w", err)
		}
		columns[name] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("inspect graph annotations schema: %w", err)
	}
	rows.Close()

	for _, column := range []struct {
		name string
		ddl  string
	}{
		{"source", `ALTER TABLE graph_annotations ADD COLUMN source TEXT NOT NULL DEFAULT 'human'`},
		{"source_path", `ALTER TABLE graph_annotations ADD COLUMN source_path TEXT NOT NULL DEFAULT ''`},
	} {
		if columns[column.name] {
			continue
		}
		if _, err := s.db.ExecContext(ctx, column.ddl); err != nil {
			return fmt.Errorf("migrate graph annotations schema: %w", err)
		}
	}
	return nil
}

func (s *Store) migrateGraphNodeColumns(ctx context.Context) error {
	columns, err := graphTableColumns(ctx, s.db, "graph_nodes")
	if err != nil {
		return err
	}
	for _, column := range []struct {
		name string
		ddl  string
	}{
		{"content", `ALTER TABLE graph_nodes ADD COLUMN content TEXT NOT NULL DEFAULT ''`},
		{"properties", `ALTER TABLE graph_nodes ADD COLUMN properties TEXT NOT NULL DEFAULT '{}'`},
		{"start_line", `ALTER TABLE graph_nodes ADD COLUMN start_line INTEGER NOT NULL DEFAULT 0`},
		{"end_line", `ALTER TABLE graph_nodes ADD COLUMN end_line INTEGER NOT NULL DEFAULT 0`},
	} {
		if columns[column.name] {
			continue
		}
		if _, err := s.db.ExecContext(ctx, column.ddl); err != nil {
			return fmt.Errorf("migrate graph nodes schema: %w", err)
		}
	}

	ftsColumns, err := graphTableColumns(ctx, s.db, "graph_nodes_fts")
	if err != nil {
		return err
	}
	if ftsColumns["content"] {
		return nil
	}
	if _, err := s.db.ExecContext(ctx, `DROP TABLE graph_nodes_fts`); err != nil {
		return fmt.Errorf("rebuild graph search schema: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, `CREATE VIRTUAL TABLE graph_nodes_fts USING fts5(
        id UNINDEXED, namespace UNINDEXED, name, summary, content, tokenize='unicode61')`); err != nil {
		return fmt.Errorf("create graph search schema: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO graph_nodes_fts(id, namespace, name, summary, content)
        SELECT id, namespace, name, summary, content FROM graph_nodes`); err != nil {
		return fmt.Errorf("backfill graph search index: %w", err)
	}
	return nil
}

func graphTableColumns(ctx context.Context, db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.QueryContext(ctx, "PRAGMA table_info("+table+")")
	if err != nil {
		return nil, fmt.Errorf("inspect %s schema: %w", table, err)
	}
	defer rows.Close()
	columns := map[string]bool{}
	for rows.Next() {
		var cid, notNull, pk int
		var name, columnType string
		var defaultValue any
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &pk); err != nil {
			return nil, err
		}
		columns[name] = true
	}
	return columns, rows.Err()
}

// UpsertGraphNode writes a graph node, refreshes its FTS entry, and mirrors it
// as a memory record (type graph_node) so memory search and workflow recall
// can find graph concepts. Callers should pass a stable ID so rebuilds update
// in place instead of duplicating.
func (s *Store) UpsertGraphNode(ctx context.Context, node GraphNode) (GraphNode, error) {
	node.Namespace = normalizeNamespace(node.Namespace)
	node.Kind = strings.TrimSpace(strings.ToLower(node.Kind))
	node.Name = strings.TrimSpace(node.Name)
	if node.ID == "" {
		return GraphNode{}, fmt.Errorf("graph node ID is required")
	}
	if node.Name == "" {
		return GraphNode{}, fmt.Errorf("graph node name is required")
	}
	now := time.Now().UTC()
	if node.CreatedAt.IsZero() {
		node.CreatedAt = now
	}
	node.UpdatedAt = now

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return GraphNode{}, fmt.Errorf("start graph node transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if node.Properties == "" {
		node.Properties = "{}"
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO graph_nodes (
        id, namespace, kind, name, path, package, summary, content, properties, start_line, end_line, degree, created_at, updated_at
    ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
    ON CONFLICT(id) DO UPDATE SET
        namespace=excluded.namespace, kind=excluded.kind, name=excluded.name,
        path=excluded.path, package=excluded.package, summary=excluded.summary,
        content=excluded.content, properties=excluded.properties,
        start_line=excluded.start_line, end_line=excluded.end_line,
        updated_at=excluded.updated_at`,
		node.ID, node.Namespace, node.Kind, node.Name, node.Path, node.Package, node.Summary,
		node.Content, node.Properties, node.StartLine, node.EndLine,
		node.Degree, node.CreatedAt.Format(time.RFC3339Nano), node.UpdatedAt.Format(time.RFC3339Nano))
	if err != nil {
		return GraphNode{}, fmt.Errorf("write graph node: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM graph_nodes_fts WHERE id = ?`, node.ID); err != nil {
		return GraphNode{}, fmt.Errorf("refresh graph node index: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO graph_nodes_fts(id, namespace, name, summary, content) VALUES (?, ?, ?, ?, ?)`,
		node.ID, node.Namespace, node.Name, node.Summary, node.Content); err != nil {
		return GraphNode{}, fmt.Errorf("index graph node: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return GraphNode{}, fmt.Errorf("commit graph node transaction: %w", err)
	}

	// Mirror into durable memory so FTS search/recall sees graph concepts.
	content := graphNodeMemoryContent(node)
	if _, err := s.Upsert(ctx, Record{
		ID:        graphMirrorRecordPrefix + node.ID,
		Namespace: node.Namespace,
		Type:      "graph_node",
		Content:   content,
		SourceRef: graphMirrorSourceRef(node.Namespace),
	}); err != nil {
		return GraphNode{}, fmt.Errorf("mirror graph node into memory: %w", err)
	}
	return node, nil
}

// UpsertGraphEdge writes a graph edge. Callers should pass a stable ID derived
// from (source, target, kind) so rebuilds update in place.
func (s *Store) UpsertGraphEdge(ctx context.Context, edge GraphEdge) (GraphEdge, error) {
	edge.Namespace = normalizeNamespace(edge.Namespace)
	edge.Kind = strings.TrimSpace(strings.ToLower(edge.Kind))
	if edge.ID == "" {
		return GraphEdge{}, fmt.Errorf("graph edge ID is required")
	}
	if edge.SourceID == "" || edge.TargetID == "" {
		return GraphEdge{}, fmt.Errorf("graph edge source and target are required")
	}
	if edge.Confidence == "" {
		edge.Confidence = GraphConfidenceExtracted
	}
	now := time.Now().UTC()
	if edge.CreatedAt.IsZero() {
		edge.CreatedAt = now
	}
	edge.UpdatedAt = now

	_, err := s.db.ExecContext(ctx, `INSERT INTO graph_edges (
        id, namespace, source_id, target_id, kind, confidence, evidence, created_at, updated_at
    ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
    ON CONFLICT(id) DO UPDATE SET
        namespace=excluded.namespace, source_id=excluded.source_id, target_id=excluded.target_id,
        kind=excluded.kind, confidence=excluded.confidence, evidence=excluded.evidence,
        updated_at=excluded.updated_at`,
		edge.ID, edge.Namespace, edge.SourceID, edge.TargetID, edge.Kind, edge.Confidence, edge.Evidence,
		edge.CreatedAt.Format(time.RFC3339Nano), edge.UpdatedAt.Format(time.RFC3339Nano))
	if err != nil {
		return GraphEdge{}, fmt.Errorf("write graph edge: %w", err)
	}
	return edge, nil
}

// UpsertGraphAnnotation stores a guidance note and mirrors it as a graph_node
// memory record. Existing graph-aware semantic recall therefore includes the
// guidance without requiring each workflow to learn a separate annotation type.
// An empty Source defaults to human; file-derived notes carry the document path
// they were extracted from.
func (s *Store) UpsertGraphAnnotation(ctx context.Context, annotation GraphAnnotation) (GraphAnnotation, error) {
	annotation.Namespace = normalizeNamespace(annotation.Namespace)
	annotation.NodeID = strings.TrimSpace(annotation.NodeID)
	annotation.Content = strings.TrimSpace(annotation.Content)
	annotation.Source = strings.TrimSpace(strings.ToLower(annotation.Source))
	if annotation.Source == "" {
		annotation.Source = GraphAnnotationHuman
	}
	annotation.SourcePath = strings.TrimSpace(annotation.SourcePath)
	if annotation.ID == "" || annotation.NodeID == "" || annotation.Content == "" {
		return GraphAnnotation{}, fmt.Errorf("graph annotation ID, node ID, and content are required")
	}
	now := time.Now().UTC()
	if annotation.CreatedAt.IsZero() {
		annotation.CreatedAt = now
	}
	annotation.UpdatedAt = now
	_, err := s.db.ExecContext(ctx, `INSERT INTO graph_annotations (id, namespace, node_id, content, source, source_path, created_at, updated_at)
        VALUES (?, ?, ?, ?, ?, ?, ?, ?)
        ON CONFLICT(id) DO UPDATE SET content=excluded.content, source=excluded.source, source_path=excluded.source_path, updated_at=excluded.updated_at`,
		annotation.ID, annotation.Namespace, annotation.NodeID, annotation.Content,
		annotation.Source, annotation.SourcePath,
		annotation.CreatedAt.Format(time.RFC3339Nano), annotation.UpdatedAt.Format(time.RFC3339Nano))
	if err != nil {
		return GraphAnnotation{}, fmt.Errorf("write graph annotation: %w", err)
	}
	origin := "Human guidance"
	if annotation.Source == GraphAnnotationFile {
		origin = "Guidance from " + annotation.SourcePath
	}
	if _, err := s.Upsert(ctx, Record{
		ID:        graphAnnotationRecordPrefix + annotation.ID,
		Namespace: annotation.Namespace,
		Type:      "graph_node",
		Priority:  90,
		Content:   origin + " for " + annotation.NodeID + ": " + annotation.Content,
		SourceRef: graphAnnotationSourceRef(annotation.Namespace, annotation.NodeID),
	}); err != nil {
		return GraphAnnotation{}, fmt.Errorf("mirror graph annotation into memory: %w", err)
	}
	return annotation, nil
}

// GraphAnnotations lists durable guidance for one graph node, across both the
// human and file-derived layers.
func (s *Store) GraphAnnotations(ctx context.Context, namespace, nodeID string) ([]GraphAnnotation, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, namespace, node_id, content, source, source_path, created_at, updated_at
        FROM graph_annotations WHERE namespace = ? AND node_id = ? ORDER BY updated_at DESC`, normalizeNamespace(namespace), nodeID)
	if err != nil {
		return nil, fmt.Errorf("list graph annotations: %w", err)
	}
	defer rows.Close()
	// An empty slice is intentional: API clients should receive [] rather than
	// null so an unannotated node has a stable collection shape.
	annotations := make([]GraphAnnotation, 0)
	for rows.Next() {
		var annotation GraphAnnotation
		var createdAt, updatedAt string
		if err := rows.Scan(&annotation.ID, &annotation.Namespace, &annotation.NodeID, &annotation.Content,
			&annotation.Source, &annotation.SourcePath, &createdAt, &updatedAt); err != nil {
			return nil, err
		}
		annotation.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdAt)
		annotation.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedAt)
		annotations = append(annotations, annotation)
	}
	return annotations, rows.Err()
}

// DeleteFileAnnotationsExcept removes file-derived annotations outside the
// keep set, together with their memory mirrors. Rebuilds call it with the IDs
// just derived from the current documents so edited or removed docs leave no
// stale guidance. Human-authored annotations are never touched.
func (s *Store) DeleteFileAnnotationsExcept(ctx context.Context, namespace string, keepIDs []string) error {
	namespace = normalizeNamespace(namespace)
	// json.Marshal(nil) is "null", which json_each reads as a single NULL row
	// and so poisons NOT IN; an empty keep set must prune everything instead.
	if len(keepIDs) == 0 {
		keepIDs = []string{}
	}
	keepJSON, err := json.Marshal(keepIDs)
	if err != nil {
		return fmt.Errorf("encode annotation keep set: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM graph_annotations
        WHERE namespace = ? AND source = ? AND id NOT IN (SELECT value FROM json_each(?))`,
		namespace, GraphAnnotationFile, string(keepJSON))
	if err != nil {
		return fmt.Errorf("list stale file annotations: %w", err)
	}
	var stale []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return fmt.Errorf("list stale file annotations: %w", err)
		}
		stale = append(stale, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("list stale file annotations: %w", err)
	}
	rows.Close()
	if len(stale) == 0 {
		return nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("start file annotation cleanup: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, id := range stale {
		if _, err := tx.ExecContext(ctx, `DELETE FROM graph_annotations WHERE id = ?`, id); err != nil {
			return fmt.Errorf("delete stale file annotation: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM memory_fts WHERE id = ?`, graphAnnotationRecordPrefix+id); err != nil {
			return fmt.Errorf("delete stale file annotation index: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM memories WHERE id = ?`, graphAnnotationRecordPrefix+id); err != nil {
			return fmt.Errorf("delete stale file annotation mirror: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit file annotation cleanup: %w", err)
	}
	return nil
}

// RefreshGraphDegrees recomputes the degree column for every node in a
// namespace from the current edge set. Call once after a batch of edge writes.
func (s *Store) RefreshGraphDegrees(ctx context.Context, namespace string) error {
	namespace = normalizeNamespace(namespace)
	_, err := s.db.ExecContext(ctx, `WITH endpoint_counts AS (
        SELECT source_id AS id, COUNT(*) AS degree FROM graph_edges WHERE namespace = ? GROUP BY source_id
        UNION ALL
        SELECT target_id AS id, COUNT(*) AS degree FROM graph_edges WHERE namespace = ? GROUP BY target_id
    ), degrees AS (
        SELECT id, SUM(degree) AS degree FROM endpoint_counts GROUP BY id
    )
    UPDATE graph_nodes
    SET degree = COALESCE((SELECT degree FROM degrees WHERE degrees.id = graph_nodes.id), 0)
    WHERE namespace = ?`, namespace, namespace, namespace)
	if err != nil {
		return fmt.Errorf("refresh graph degrees: %w", err)
	}
	return nil
}

// GetGraphNode returns a graph node by ID.
func (s *Store) GetGraphNode(ctx context.Context, id string) (GraphNode, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id, namespace, kind, name, path, package, summary, content, properties, start_line, end_line, degree, created_at, updated_at
        FROM graph_nodes WHERE id = ?`, id)
	return scanGraphNode(row)
}

// GraphNodes returns all nodes in a namespace.
func (s *Store) GraphNodes(ctx context.Context, namespace string) ([]GraphNode, error) {
	namespace = normalizeNamespace(namespace)
	rows, err := s.db.QueryContext(ctx, `SELECT id, namespace, kind, name, path, package, summary, content, properties, start_line, end_line, degree, created_at, updated_at
        FROM graph_nodes WHERE namespace = ? ORDER BY degree DESC, name`, namespace)
	if err != nil {
		return nil, fmt.Errorf("list graph nodes: %w", err)
	}
	defer rows.Close()
	return collectGraphNodes(rows)
}

// GraphNodesByKind returns a bounded, highest-degree-first architectural slice
// of a graph. It deliberately avoids loading every symbol for browser views.
func (s *Store) GraphNodesByKind(ctx context.Context, namespace, kind string, limit int) ([]GraphNode, error) {
	namespace = normalizeNamespace(namespace)
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, namespace, kind, name, path, package, summary, content, properties, start_line, end_line, degree, created_at, updated_at
        FROM graph_nodes WHERE namespace = ? AND kind = ? ORDER BY degree DESC, name LIMIT ?`, namespace, kind, limit)
	if err != nil {
		return nil, fmt.Errorf("list graph nodes by kind: %w", err)
	}
	defer rows.Close()
	return collectGraphNodes(rows)
}

// GraphNodeKindCounts returns the number of nodes in each kind without
// materializing the graph.
func (s *Store) GraphNodeKindCounts(ctx context.Context, namespace string) (map[string]int, error) {
	namespace = normalizeNamespace(namespace)
	rows, err := s.db.QueryContext(ctx, `SELECT kind, COUNT(*) FROM graph_nodes WHERE namespace = ? GROUP BY kind`, namespace)
	if err != nil {
		return nil, fmt.Errorf("count graph node kinds: %w", err)
	}
	defer rows.Close()
	counts := make(map[string]int)
	for rows.Next() {
		var kind string
		var count int
		if err := rows.Scan(&kind, &count); err != nil {
			return nil, fmt.Errorf("scan graph node kind count: %w", err)
		}
		counts[kind] = count
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate graph node kind counts: %w", err)
	}
	return counts, nil
}

// GraphEdges returns all edges in a namespace.
func (s *Store) GraphEdges(ctx context.Context, namespace string) ([]GraphEdge, error) {
	namespace = normalizeNamespace(namespace)
	rows, err := s.db.QueryContext(ctx, `SELECT id, namespace, source_id, target_id, kind, confidence, evidence, created_at, updated_at
        FROM graph_edges WHERE namespace = ?`, namespace)
	if err != nil {
		return nil, fmt.Errorf("list graph edges: %w", err)
	}
	defer rows.Close()
	return collectGraphEdges(rows)
}

// GraphEdgesForNodes returns edges touching any of the given node IDs, in
// either direction, ordered and capped at limit+1 rows so callers can detect
// truncation without materializing more than they asked for. Unlike
// GraphEdges, it never touches rows outside the requested node set — bounded
// multi-hop traversal (ScopedExport) calls it once per hop so a namespace's
// total edge count never bounds the cost of a small focused subgraph.
func (s *Store) GraphEdgesForNodes(ctx context.Context, namespace string, nodeIDs []string, limit int) ([]GraphEdge, bool, error) {
	namespace = normalizeNamespace(namespace)
	if len(nodeIDs) == 0 {
		return nil, false, nil
	}
	if limit <= 0 {
		limit = 2000
	}
	idsJSON, err := json.Marshal(nodeIDs)
	if err != nil {
		return nil, false, fmt.Errorf("encode graph node IDs: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, namespace, source_id, target_id, kind, confidence, evidence, created_at, updated_at
        FROM graph_edges WHERE namespace = ? AND (
            source_id IN (SELECT value FROM json_each(?)) OR
            target_id IN (SELECT value FROM json_each(?))
        ) ORDER BY id LIMIT ?`, namespace, string(idsJSON), string(idsJSON), limit+1)
	if err != nil {
		return nil, false, fmt.Errorf("list graph edges for nodes: %w", err)
	}
	edges, err := collectGraphEdges(rows)
	rows.Close()
	if err != nil {
		return nil, false, err
	}
	hasMore := len(edges) > limit
	if hasMore {
		edges = edges[:limit]
	}
	return edges, hasMore, nil
}

// GraphEdgesBetweenNodes returns edges whose source AND target are both in
// the given ID set, capped at limit+1 rows so callers can detect truncation.
// Unlike GraphEdgesForNodes (which matches source OR target and so pulls in
// every edge to nodes outside the set — e.g. a table's edges to tens of
// thousands of columns), this only returns edges strictly within the given
// node set. That is the right shape for a compact hierarchy/relationship
// view over a bounded set of nodes (e.g. an architecture-level schema/table
// map) where nodes outside the set must never appear, and where the cost
// must stay proportional to the given set, not to how many columns hang off
// of it.
func (s *Store) GraphEdgesBetweenNodes(ctx context.Context, namespace string, nodeIDs []string, limit int) ([]GraphEdge, bool, error) {
	namespace = normalizeNamespace(namespace)
	if len(nodeIDs) == 0 {
		return nil, false, nil
	}
	if limit <= 0 {
		limit = 2000
	}
	idsJSON, err := json.Marshal(nodeIDs)
	if err != nil {
		return nil, false, fmt.Errorf("encode graph node IDs: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, namespace, source_id, target_id, kind, confidence, evidence, created_at, updated_at
        FROM graph_edges WHERE namespace = ?
            AND source_id IN (SELECT value FROM json_each(?))
            AND target_id IN (SELECT value FROM json_each(?))
        ORDER BY id LIMIT ?`, namespace, string(idsJSON), string(idsJSON), limit+1)
	if err != nil {
		return nil, false, fmt.Errorf("list graph edges between nodes: %w", err)
	}
	edges, err := collectGraphEdges(rows)
	rows.Close()
	if err != nil {
		return nil, false, err
	}
	hasMore := len(edges) > limit
	if hasMore {
		edges = edges[:limit]
	}
	return edges, hasMore, nil
}

// GetGraphNodesByIDs batch-loads nodes by their stored IDs. Callers that
// discover new node IDs incrementally (e.g. bounded BFS traversal) should use
// this instead of one GetGraphNode call per ID.
func (s *Store) GetGraphNodesByIDs(ctx context.Context, ids []string) ([]GraphNode, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	idsJSON, err := json.Marshal(ids)
	if err != nil {
		return nil, fmt.Errorf("encode graph node IDs: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, namespace, kind, name, path, package, summary, content, properties, start_line, end_line, degree, created_at, updated_at
        FROM graph_nodes WHERE id IN (SELECT value FROM json_each(?))`, string(idsJSON))
	if err != nil {
		return nil, fmt.Errorf("batch load graph nodes: %w", err)
	}
	defer rows.Close()
	return collectGraphNodes(rows)
}

// GraphNeighbors returns the edges touching a node (in either direction) and
// the nodes at the other end of those edges.
func (s *Store) GraphNeighbors(ctx context.Context, namespace, nodeID string) ([]GraphEdge, []GraphNode, error) {
	namespace = normalizeNamespace(namespace)
	rows, err := s.db.QueryContext(ctx, `SELECT id, namespace, source_id, target_id, kind, confidence, evidence, created_at, updated_at
        FROM graph_edges WHERE namespace = ? AND (source_id = ? OR target_id = ?)`, namespace, nodeID, nodeID)
	if err != nil {
		return nil, nil, fmt.Errorf("list graph neighbors: %w", err)
	}
	edges, err := collectGraphEdges(rows)
	rows.Close()
	if err != nil {
		return nil, nil, err
	}
	if len(edges) == 0 {
		return edges, nil, nil
	}

	seen := make(map[string]bool, len(edges))
	var ids []string
	for _, edge := range edges {
		other := edge.TargetID
		if other == nodeID {
			other = edge.SourceID
		}
		if !seen[other] {
			seen[other] = true
			ids = append(ids, other)
		}
	}
	idsJSON, err := json.Marshal(ids)
	if err != nil {
		return nil, nil, fmt.Errorf("encode neighbor IDs: %w", err)
	}
	nodeRows, err := s.db.QueryContext(ctx, `SELECT id, namespace, kind, name, path, package, summary, content, properties, start_line, end_line, degree, created_at, updated_at
        FROM graph_nodes WHERE id IN (SELECT value FROM json_each(?))`, string(idsJSON))
	if err != nil {
		return nil, nil, fmt.Errorf("load graph neighbor nodes: %w", err)
	}
	defer nodeRows.Close()
	nodes, err := collectGraphNodes(nodeRows)
	if err != nil {
		return nil, nil, err
	}
	return edges, nodes, nil
}

// GraphNeighborPage returns one stable, bounded page of a node's direct
// relationships. Browsers use it for progressive exploration of large graphs.
// Offset pagination keeps the API simple while the client caches loaded pages.
func (s *Store) GraphNeighborPage(ctx context.Context, namespace, nodeID string, limit, offset int) ([]GraphEdge, []GraphNode, bool, error) {
	return s.graphNeighborPage(ctx, namespace, nodeID, limit, offset, nil)
}

// GraphNeighborPageKinds is GraphNeighborPage with the neighbor kind filter
// applied before LIMIT/OFFSET. This matters for domain-specific views: if a
// high-degree node has many code relationships, filtering an ordinary page
// after it is fetched can yield an empty database page even when database
// relationships exist later in the stable ordering.
func (s *Store) GraphNeighborPageKinds(ctx context.Context, namespace, nodeID string, limit, offset int, kinds []string) ([]GraphEdge, []GraphNode, bool, error) {
	return s.graphNeighborPage(ctx, namespace, nodeID, limit, offset, kinds)
}

func (s *Store) graphNeighborPage(ctx context.Context, namespace, nodeID string, limit, offset int, kinds []string) ([]GraphEdge, []GraphNode, bool, error) {
	namespace = normalizeNamespace(namespace)
	if limit <= 0 {
		limit = 160
	}
	if limit > 500 {
		limit = 500
	}
	if offset < 0 {
		offset = 0
	}
	query := `SELECT e.id, e.namespace, e.source_id, e.target_id, e.kind, e.confidence, e.evidence, e.created_at, e.updated_at
        FROM graph_edges e WHERE e.namespace = ? AND (e.source_id = ? OR e.target_id = ?)`
	args := []any{namespace, nodeID, nodeID}
	if len(kinds) > 0 {
		kindsJSON, err := json.Marshal(kinds)
		if err != nil {
			return nil, nil, false, fmt.Errorf("encode graph neighbor kinds: %w", err)
		}
		query += ` AND EXISTS (
            SELECT 1 FROM graph_nodes n
            WHERE n.id = CASE WHEN e.source_id = ? THEN e.target_id ELSE e.source_id END
              AND n.namespace = e.namespace
              AND n.kind IN (SELECT value FROM json_each(?))
        )`
		args = append(args, nodeID, string(kindsJSON))
	}
	query += ` ORDER BY e.id LIMIT ? OFFSET ?`
	args = append(args, limit+1, offset)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, nil, false, fmt.Errorf("list graph neighbor page: %w", err)
	}
	edges, err := collectGraphEdges(rows)
	rows.Close()
	if err != nil {
		return nil, nil, false, err
	}
	hasMore := len(edges) > limit
	if hasMore {
		edges = edges[:limit]
	}
	if len(edges) == 0 {
		return edges, nil, hasMore, nil
	}

	seen := make(map[string]bool, len(edges))
	ids := make([]string, 0, len(edges))
	for _, edge := range edges {
		other := edge.TargetID
		if other == nodeID {
			other = edge.SourceID
		}
		if !seen[other] {
			seen[other] = true
			ids = append(ids, other)
		}
	}
	idsJSON, err := json.Marshal(ids)
	if err != nil {
		return nil, nil, false, fmt.Errorf("encode paged graph neighbor IDs: %w", err)
	}
	nodeRows, err := s.db.QueryContext(ctx, `SELECT id, namespace, kind, name, path, package, summary, content, properties, start_line, end_line, degree, created_at, updated_at
        FROM graph_nodes WHERE id IN (SELECT value FROM json_each(?))`, string(idsJSON))
	if err != nil {
		return nil, nil, false, fmt.Errorf("load paged graph neighbor nodes: %w", err)
	}
	defer nodeRows.Close()
	nodes, err := collectGraphNodes(nodeRows)
	if err != nil {
		return nil, nil, false, err
	}
	return edges, nodes, hasMore, nil
}

// GraphFindNodes looks nodes up by name, summary, and content with FTS5,
// degrading to a LIKE search when the query cannot be expressed as FTS syntax.
func (s *Store) GraphFindNodes(ctx context.Context, namespace, query string, limit int) ([]GraphNode, error) {
	return s.GraphFindNodesKinds(ctx, namespace, query, limit, nil)
}

func (s *Store) GraphFindNodesKinds(ctx context.Context, namespace, query string, limit int, kinds []string) ([]GraphNode, error) {
	namespace = normalizeNamespace(namespace)
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}
	ftsQuery := buildFTSQuery(query)
	if ftsQuery == "" {
		return nil, nil
	}
	filter := ""
	args := []any{ftsQuery, namespace}
	fallbackArgs := []any{namespace, "%" + strings.TrimSpace(query) + "%", "%" + strings.TrimSpace(query) + "%", "%" + strings.TrimSpace(query) + "%"}
	if len(kinds) > 0 {
		filter = " AND n.kind IN (" + strings.TrimSuffix(strings.Repeat("?,", len(kinds)), ",") + ")"
		for _, kind := range kinds {
			args = append(args, kind)
			fallbackArgs = append(fallbackArgs, kind)
		}
	}
	rows, err := s.db.QueryContext(ctx, `SELECT n.id, n.namespace, n.kind, n.name, n.path, n.package, n.summary, n.content, n.properties, n.start_line, n.end_line, n.degree, n.created_at, n.updated_at
        FROM graph_nodes_fts f JOIN graph_nodes n ON n.id = f.id
        WHERE graph_nodes_fts MATCH ? AND n.namespace = ?`+filter+`
        ORDER BY bm25(graph_nodes_fts), n.degree DESC LIMIT ?`, append(args, limit)...)
	if err == nil {
		defer rows.Close()
		return collectGraphNodes(rows)
	}
	rows, fallbackErr := s.db.QueryContext(ctx, `SELECT id, namespace, kind, name, path, package, summary, content, properties, start_line, end_line, degree, created_at, updated_at
        FROM graph_nodes n WHERE namespace = ? AND (name LIKE ? OR summary LIKE ? OR content LIKE ?)`+filter+`
        ORDER BY degree DESC, name LIMIT ?`, append(fallbackArgs, limit)...)
	if fallbackErr != nil {
		return nil, fmt.Errorf("find graph nodes: %w", err)
	}
	defer rows.Close()
	return collectGraphNodes(rows)
}

// GraphFindNodesByName returns the nodes whose name equals the given name,
// ignoring case, most connected first. Full-text search ranks a short name
// below the longer names that contain it (a type below its own methods), so
// callers resolving a specific node should try this before GraphFindNodes.
func (s *Store) GraphFindNodesByName(ctx context.Context, namespace, name string, limit int) ([]GraphNode, error) {
	namespace = normalizeNamespace(namespace)
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, nil
	}
	if limit <= 0 || limit > 50 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, namespace, kind, name, path, package, summary, content, properties, start_line, end_line, degree, created_at, updated_at
        FROM graph_nodes WHERE namespace = ? AND name = ? COLLATE NOCASE
        ORDER BY degree DESC, id LIMIT ?`, namespace, name, limit)
	if err != nil {
		return nil, fmt.Errorf("find graph nodes by name: %w", err)
	}
	defer rows.Close()
	return collectGraphNodes(rows)
}

// DeleteGraphNamespace removes all nodes, edges, and mirrored memory records
// for a namespace.
func (s *Store) DeleteGraphNamespace(ctx context.Context, namespace string) error {
	namespace = normalizeNamespace(namespace)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("start graph delete transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	statements := []struct {
		query string
		args  []any
	}{
		{`DELETE FROM graph_evidence WHERE namespace = ?`, []any{namespace}},
		{`DELETE FROM graph_edges WHERE namespace = ?`, []any{namespace}},
		{`DELETE FROM graph_annotations WHERE namespace = ?`, []any{namespace}},
		{`DELETE FROM graph_nodes_fts WHERE namespace = ?`, []any{namespace}},
		{`DELETE FROM graph_nodes WHERE namespace = ?`, []any{namespace}},
		{`DELETE FROM memory_fts WHERE id IN (SELECT id FROM memories WHERE namespace = ? AND source_ref = ?)`,
			[]any{namespace, graphMirrorSourceRef(namespace)}},
		{`DELETE FROM memories WHERE namespace = ? AND source_ref = ?`, []any{namespace, graphMirrorSourceRef(namespace)}},
		{`DELETE FROM memory_fts WHERE id IN (SELECT id FROM memories WHERE namespace = ? AND source_ref LIKE ?)`, []any{namespace, "graph-annotation/" + namespace + "/%"}},
		{`DELETE FROM memories WHERE namespace = ? AND source_ref LIKE ?`, []any{namespace, "graph-annotation/" + namespace + "/%"}},
	}
	for _, stmt := range statements {
		if _, err := tx.ExecContext(ctx, stmt.query, stmt.args...); err != nil {
			return fmt.Errorf("delete graph namespace: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit graph delete transaction: %w", err)
	}
	return nil
}

func graphNodeMemoryContent(node GraphNode) string {
	content := node.Name
	if node.Summary != "" {
		content += " — " + node.Summary
	}
	if node.Content != "" {
		content += "\n\n" + node.Content
	}
	return content
}

func scanGraphNode(row rowScanner) (GraphNode, error) {
	var node GraphNode
	var createdAt, updatedAt string
	if err := row.Scan(&node.ID, &node.Namespace, &node.Kind, &node.Name, &node.Path, &node.Package,
		&node.Summary, &node.Content, &node.Properties, &node.StartLine, &node.EndLine,
		&node.Degree, &createdAt, &updatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return GraphNode{}, fmt.Errorf("graph node not found")
		}
		return GraphNode{}, err
	}
	node.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdAt)
	node.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedAt)
	return node, nil
}

func collectGraphNodes(rows *sql.Rows) ([]GraphNode, error) {
	var nodes []GraphNode
	for rows.Next() {
		node, err := scanGraphNode(rows)
		if err != nil {
			return nil, err
		}
		nodes = append(nodes, node)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return nodes, nil
}

func scanGraphEdge(row rowScanner) (GraphEdge, error) {
	var edge GraphEdge
	var createdAt, updatedAt string
	if err := row.Scan(&edge.ID, &edge.Namespace, &edge.SourceID, &edge.TargetID, &edge.Kind,
		&edge.Confidence, &edge.Evidence, &createdAt, &updatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return GraphEdge{}, fmt.Errorf("graph edge not found")
		}
		return GraphEdge{}, err
	}
	edge.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdAt)
	edge.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedAt)
	return edge, nil
}

func collectGraphEdges(rows *sql.Rows) ([]GraphEdge, error) {
	var edges []GraphEdge
	for rows.Next() {
		edge, err := scanGraphEdge(rows)
		if err != nil {
			return nil, err
		}
		edges = append(edges, edge)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return edges, nil
}
