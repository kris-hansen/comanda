package graphviewer

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kris-hansen/comanda/utils/knowledgegraph"
	"github.com/kris-hansen/comanda/utils/semanticmemory"
)

func TestAPIExportsSearchesAndFocusesGraph(t *testing.T) {
	store, err := semanticmemory.Open(filepath.Join(t.TempDir(), "graph.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()
	alpha, err := store.UpsertGraphNode(ctx, semanticmemory.GraphNode{ID: "demo|alpha", Namespace: "demo", Kind: semanticmemory.GraphNodeFunction, Name: "Alpha", Path: "alpha.go", Summary: "entry point"})
	if err != nil {
		t.Fatal(err)
	}
	beta, err := store.UpsertGraphNode(ctx, semanticmemory.GraphNode{ID: "demo|beta", Namespace: "demo", Kind: semanticmemory.GraphNodeType, Name: "Beta", Path: "beta.go", Summary: "shared type"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertGraphEdge(ctx, semanticmemory.GraphEdge{ID: "demo|edge", Namespace: "demo", SourceID: alpha.ID, TargetID: beta.ID, Kind: semanticmemory.GraphEdgeUses, Confidence: semanticmemory.GraphConfidenceExtracted}); err != nil {
		t.Fatal(err)
	}
	gamma, err := store.UpsertGraphNode(ctx, semanticmemory.GraphNode{ID: "demo|gamma", Namespace: "demo", Kind: semanticmemory.GraphNodeFunction, Name: "Gamma", Path: "gamma.go", Summary: "secondary entry point"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertGraphEdge(ctx, semanticmemory.GraphEdge{ID: "demo|edge-two", Namespace: "demo", SourceID: alpha.ID, TargetID: gamma.ID, Kind: semanticmemory.GraphEdgeUses, Confidence: semanticmemory.GraphConfidenceExtracted}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertGraphNode(ctx, semanticmemory.GraphNode{ID: "demo|component", Namespace: "demo", Kind: semanticmemory.GraphNodeComponent, Name: "app", Path: ".", Summary: "application component"}); err != nil {
		t.Fatal(err)
	}
	if err := store.RefreshGraphDegrees(ctx, "demo"); err != nil {
		t.Fatal(err)
	}

	api := NewAPI(func(_ context.Context, namespace string) (*knowledgegraph.Querier, func() error, error) {
		if namespace != "" && namespace != "demo" {
			return nil, nil, &notFoundError{namespace}
		}
		return knowledgegraph.NewQuerier(store, "demo"), func() error { return nil }, nil
	})

	graph := requestJSON(t, api, "/api/v1/graph")
	if got := len(graph["nodes"].([]any)); got != 4 {
		t.Fatalf("graph nodes = %d, want 4", got)
	}
	overview := requestJSON(t, api, "/api/v1/overview")
	if got := len(overview["nodes"].([]any)); got != 1 {
		t.Fatalf("overview node count = %d, want 1", got)
	}
	search := requestJSON(t, api, "/api/v1/search?q=Alpha")
	if got := len(search["nodes"].([]any)); got != 1 {
		t.Fatalf("search node count = %d, want 1", got)
	}
	focused := requestJSON(t, api, "/api/v1/subgraph?focus=alpha&depth=2")
	subgraph := focused["graph"].(map[string]any)
	if got := len(subgraph["nodes"].([]any)); got != 3 {
		t.Fatalf("focused graph nodes = %d, want 3", got)
	}
	neighbors := requestJSON(t, api, "/api/v1/neighbors?focus=alpha&limit=1")
	if hasMore, ok := neighbors["has_more"].(bool); !ok || !hasMore {
		t.Fatalf("neighbors has_more = %#v, want true", neighbors["has_more"])
	}
	neighborGraph := neighbors["graph"].(map[string]any)
	if got := len(neighborGraph["nodes"].([]any)); got != 2 {
		t.Fatalf("neighbor page nodes = %d, want 2", got)
	}
	emptyAnnotations := requestJSON(t, api, "/api/v1/annotations?node_id=alpha")
	if items, ok := emptyAnnotations["annotations"].([]any); !ok || len(items) != 0 {
		t.Fatalf("empty annotations = %#v, want an empty array", emptyAnnotations["annotations"])
	}

	annotationRequest := httptest.NewRequest(http.MethodPost, "/api/v1/annotations", strings.NewReader(`{"node_id":"alpha","content":"Do not change this boundary without a migration."}`))
	annotationRequest.Header.Set("Content-Type", "application/json")
	annotationResponse := httptest.NewRecorder()
	api.ServeHTTP(annotationResponse, annotationRequest)
	if annotationResponse.Code != http.StatusCreated {
		t.Fatalf("POST annotation status = %d, body = %s", annotationResponse.Code, annotationResponse.Body.String())
	}
	annotations := requestJSON(t, api, "/api/v1/annotations?node_id=alpha")
	items := annotations["annotations"].([]any)
	if len(items) != 1 {
		t.Fatalf("annotation count = %d, want 1", len(items))
	}
	if got := items[0].(map[string]any)["content"]; got != "Do not change this boundary without a migration." {
		t.Fatalf("annotation content = %q", got)
	}
	// Viewer POSTs carry no source; the store must default them to the human layer.
	if got := items[0].(map[string]any)["source"]; got != "human" {
		t.Fatalf("annotation source = %q, want human", got)
	}
}

func TestAPIValidatesSearchAndFocus(t *testing.T) {
	api := NewAPI(func(context.Context, string) (*knowledgegraph.Querier, func() error, error) {
		return nil, func() error { return nil }, nil
	})
	for _, path := range []string{"/api/v1/search", "/api/v1/query", "/api/v1/subgraph", "/api/v1/neighbors"} {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		api.ServeHTTP(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want %d", path, w.Code, http.StatusBadRequest)
		}
	}
}

func TestAPIOnlyAllowsAnnotationWrites(t *testing.T) {
	api := NewAPI(func(context.Context, string) (*knowledgegraph.Querier, func() error, error) {
		return nil, func() error { return nil }, nil
	})
	r := httptest.NewRequest(http.MethodPost, "/api/v1/graph", nil)
	w := httptest.NewRecorder()
	api.ServeHTTP(w, r)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST graph status = %d, want %d", w.Code, http.StatusMethodNotAllowed)
	}
	if got := w.Header().Get("Access-Control-Allow-Methods"); !strings.Contains(got, http.MethodPost) {
		t.Fatalf("CORS methods = %q, want POST", got)
	}
}

func TestAPIQueriesGraphWithSupportingSubgraph(t *testing.T) {
	store, err := semanticmemory.Open(filepath.Join(t.TempDir(), "graph.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()
	alpha, err := store.UpsertGraphNode(ctx, semanticmemory.GraphNode{ID: "demo|alpha", Namespace: "demo", Kind: semanticmemory.GraphNodeFunction, Name: "Alpha", Summary: "entry point"})
	if err != nil {
		t.Fatal(err)
	}
	beta, err := store.UpsertGraphNode(ctx, semanticmemory.GraphNode{ID: "demo|beta", Namespace: "demo", Kind: semanticmemory.GraphNodeType, Name: "Beta", Summary: "shared type"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertGraphEdge(ctx, semanticmemory.GraphEdge{ID: "demo|edge", Namespace: "demo", SourceID: alpha.ID, TargetID: beta.ID, Kind: semanticmemory.GraphEdgeUses, Confidence: semanticmemory.GraphConfidenceExtracted}); err != nil {
		t.Fatal(err)
	}

	api := NewAPI(func(_ context.Context, namespace string) (*knowledgegraph.Querier, func() error, error) {
		if namespace != "" && namespace != "demo" {
			return nil, nil, &notFoundError{namespace}
		}
		return knowledgegraph.NewQuerier(store, "demo"), func() error { return nil }, nil
	})
	response := requestJSON(t, api, "/api/v1/query?question=Alpha")
	if !strings.Contains(response["answer"].(string), `Subgraph for "Alpha"`) {
		t.Fatalf("query answer = %q", response["answer"])
	}
	graph := response["graph"].(map[string]any)
	if got := len(graph["nodes"].([]any)); got != 2 {
		t.Fatalf("query graph nodes = %d, want 2", got)
	}
}

func TestViewerUIKeepsNodeClicksSeparateFromCanvasPanning(t *testing.T) {
	page, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`data-node-id=`,
		`role="button"`,
		`if(nodeID(e))return`,
		`status.classList.add('loading')`,
		`Opening ${node?.name||'node'}…`,
		`prefers-color-scheme:dark`,
		`id="back"`,
		`Labels stay visible`,
		`Search or query`,
		`id="ask"`,
		`/api/v1/query?question=`,
		`labelPitch`,
		`factor=e.deltaY<0?1.04:.96`,
		`padTop=155`,
		`Map — stable code topology`,
		`input → selected system → output flow`,
		`marker-end="url(#arrow)"`,
		`id="scene"`,
		`function renderScene()`,
		`function applyTransform()`,
		`transform.scale=next;applyTransform()`,
		`transform.y=drag.ty+e.clientY-drag.y;applyTransform()`,
		`rowGap=Math.max(170`,
		`layerGap=Math.max(132`,
		`<h2>Guidance</h2>`,
		`a.source==='file'`,
		`document:'var(--doc)'`,
		`id="save-annotation"`,
		`/api/v1/annotations`,
		`Array.isArray(data.annotations)`,
		`Terminal ${esc(node.kind)}`,
		`function goBack()`,
		`history.push({shown,mode,selected,transform`,
		`id="focus-subgraph"`,
		`id="expand-neighbors"`,
		`/api/v1/subgraph?focus=`,
		`function expandNeighbors(id)`,
		`.result b,.result small`,
		`text-overflow:ellipsis`,
	} {
		if !strings.Contains(string(page), want) {
			t.Errorf("visualizer UI is missing %q", want)
		}
	}
}

func TestOverviewExposesDatabaseKindCountsForFilterSeeding(t *testing.T) {
	store, err := semanticmemory.Open(filepath.Join(t.TempDir(), "graph.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()

	schema, err := store.UpsertGraphNode(ctx, semanticmemory.GraphNode{ID: "demo|schema:public", Namespace: "demo", Kind: "schema", Name: "public"})
	if err != nil {
		t.Fatal(err)
	}
	table, err := store.UpsertGraphNode(ctx, semanticmemory.GraphNode{ID: "demo|table:public.users", Namespace: "demo", Kind: "table", Name: "public.users"})
	if err != nil {
		t.Fatal(err)
	}
	column, err := store.UpsertGraphNode(ctx, semanticmemory.GraphNode{ID: "demo|column:public.users.id", Namespace: "demo", Kind: "column", Name: "public.users.id"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertGraphNode(ctx, semanticmemory.GraphNode{ID: "demo|fn:main", Namespace: "demo", Kind: semanticmemory.GraphNodeFunction, Name: "main"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertGraphEdge(ctx, semanticmemory.GraphEdge{ID: "demo|e1", Namespace: "demo", SourceID: schema.ID, TargetID: table.ID, Kind: semanticmemory.GraphEdgeContains, Confidence: semanticmemory.GraphConfidenceExtracted}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertGraphEdge(ctx, semanticmemory.GraphEdge{ID: "demo|e2", Namespace: "demo", SourceID: table.ID, TargetID: column.ID, Kind: semanticmemory.GraphEdgeContains, Confidence: semanticmemory.GraphConfidenceExtracted}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertGraphEdge(ctx, semanticmemory.GraphEdge{ID: "demo|e3", Namespace: "demo", SourceID: table.ID, TargetID: column.ID, Kind: "primary_key", Confidence: semanticmemory.GraphConfidenceExtracted}); err != nil {
		t.Fatal(err)
	}

	api := NewAPI(func(_ context.Context, namespace string) (*knowledgegraph.Querier, func() error, error) {
		if namespace != "" && namespace != "demo" {
			return nil, nil, &notFoundError{namespace}
		}
		return knowledgegraph.NewQuerier(store, "demo"), func() error { return nil }, nil
	})

	overview := requestJSON(t, api, "/api/v1/overview")
	counts, ok := overview["node_kind_counts"].(map[string]any)
	if !ok {
		t.Fatalf("node_kind_counts missing or wrong shape: %#v", overview["node_kind_counts"])
	}
	for _, kind := range []string{"schema", "table", "column", semanticmemory.GraphNodeFunction} {
		if _, present := counts[kind]; !present {
			t.Errorf("node_kind_counts missing DB kind %q: %#v", kind, counts)
		}
	}

	subgraph := requestJSON(t, api, "/api/v1/subgraph?focus="+schema.ID+"&depth=2")
	graph := subgraph["graph"].(map[string]any)
	nodes := graph["nodes"].([]any)
	present := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		present[n.(map[string]any)["id"].(string)] = true
	}
	for _, e := range graph["edges"].([]any) {
		edge := e.(map[string]any)
		if !present[edge["source"].(string)] || !present[edge["target"].(string)] {
			t.Fatalf("dangling edge in scoped subgraph: %#v", edge)
		}
	}
}

func TestViewerUIStylesDatabaseKindsWithAccessibleControls(t *testing.T) {
	page, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		// A database palette distinct from the code palette, with light and
		// dark variants.
		`--db-schema:`,
		`--db-table:`,
		`--db-column:`,
		`schema:'var(--db-schema)'`,
		`table:'var(--db-table)'`,
		`column:'var(--db-column)'`,
		`.block.schema .top`,
		`.block.table .top`,
		`.block.column .top`,
		// DB-specific relationships (contains among DB nodes, key
		// constraints, foreign keys/references) get distinct, non-color-only
		// styling (dash patterns), not just the generic edge style.
		`DB_KEY_EDGES=new Set(['primary_key','unique'])`,
		`DB_FK_EDGES=new Set(['foreign_key','references'])`,
		`.edge.edge-db {`,
		`.edge.edge-db-key {`,
		`stroke-dasharray:1 3`,
		`.edge.edge-db-fk {`,
		`stroke-dasharray:7 3`,
		// Node kinds filters are seeded from the compact overview kind-count
		// metadata (not a full-graph load) as well as scoped data.
		`Object.keys(overview.node_kind_counts||{}).forEach(k=>kinds.add(k))`,
		`aria-label="Graph layer"`,
		`value="all">All / mixed`,
		`value="code">Code`,
		`value="database">Database`,
		`value="guidance">Guidance`,
		`+scopeParam()`,
		`Read Markdown`,
		`aria-label="Toggle ${esc(kind)} nodes`,
		`aria-hidden="true" style="color:`,
	} {
		if !strings.Contains(string(page), want) {
			t.Errorf("visualizer UI is missing %q", want)
		}
	}
}

// TestOverviewDatabaseScopeReturnsSchemaTableMapAndRestoresMixed proves the
// scope-aware API contract the browser relies on for "Database only": the
// architecture-level overview is non-empty and excludes code nodes when
// scope=database, and requesting the default (mixed) overview afterwards
// returns the original code-oriented overview unaffected — i.e. mixed mode
// can always be restored by simply asking for it again, statelessly.
func TestOverviewDatabaseScopeReturnsSchemaTableMapAndRestoresMixed(t *testing.T) {
	store, err := semanticmemory.Open(filepath.Join(t.TempDir(), "graph.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()

	schema, err := store.UpsertGraphNode(ctx, semanticmemory.GraphNode{ID: "demo|schema:public", Namespace: "demo", Kind: "schema", Name: "public"})
	if err != nil {
		t.Fatal(err)
	}
	table, err := store.UpsertGraphNode(ctx, semanticmemory.GraphNode{ID: "demo|table:public.users", Namespace: "demo", Kind: "table", Name: "public.users"})
	if err != nil {
		t.Fatal(err)
	}
	column, err := store.UpsertGraphNode(ctx, semanticmemory.GraphNode{ID: "demo|column:public.users.id", Namespace: "demo", Kind: "column", Name: "public.users.id"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertGraphNode(ctx, semanticmemory.GraphNode{ID: "demo|component", Namespace: "demo", Kind: semanticmemory.GraphNodeComponent, Name: "app"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertGraphEdge(ctx, semanticmemory.GraphEdge{ID: "demo|e1", Namespace: "demo", SourceID: schema.ID, TargetID: table.ID, Kind: semanticmemory.GraphEdgeContains, Confidence: semanticmemory.GraphConfidenceExtracted}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertGraphEdge(ctx, semanticmemory.GraphEdge{ID: "demo|e2", Namespace: "demo", SourceID: table.ID, TargetID: column.ID, Kind: semanticmemory.GraphEdgeContains, Confidence: semanticmemory.GraphConfidenceExtracted}); err != nil {
		t.Fatal(err)
	}
	if err := store.RefreshGraphDegrees(ctx, "demo"); err != nil {
		t.Fatal(err)
	}

	api := NewAPI(func(_ context.Context, namespace string) (*knowledgegraph.Querier, func() error, error) {
		if namespace != "" && namespace != "demo" {
			return nil, nil, &notFoundError{namespace}
		}
		return knowledgegraph.NewQuerier(store, "demo"), func() error { return nil }, nil
	})

	dbOverview := requestJSON(t, api, "/api/v1/overview?scope=database")
	dbNodes := dbOverview["nodes"].([]any)
	if len(dbNodes) == 0 {
		t.Fatal("scope=database overview returned no nodes for a graph with schema/table/column nodes")
	}
	for _, n := range dbNodes {
		kind := n.(map[string]any)["kind"].(string)
		if kind == "column" || kind == semanticmemory.GraphNodeComponent {
			t.Fatalf("scope=database overview leaked a %q node", kind)
		}
	}
	dbEdges := dbOverview["edges"].([]any)
	if len(dbEdges) == 0 {
		t.Fatal("scope=database overview returned no edges for a schema containing a table")
	}

	// Mixed mode, requested again after the database-scoped request, must
	// come back exactly as it would have without ever requesting the
	// database scope: one component node, no edges.
	mixedOverview := requestJSON(t, api, "/api/v1/overview")
	mixedNodes := mixedOverview["nodes"].([]any)
	if len(mixedNodes) != 1 {
		t.Fatalf("mixed overview node count = %d, want 1 (the component node)", len(mixedNodes))
	}
	if got := mixedNodes[0].(map[string]any)["kind"]; got != semanticmemory.GraphNodeComponent {
		t.Fatalf("mixed overview node kind = %v, want %q", got, semanticmemory.GraphNodeComponent)
	}
}

// TestSubgraphAndNeighborsDatabaseScopeStayWithinDatabaseKinds proves the
// drill-down API contract: focusing a table with scope=database returns its
// columns and database relationships (ScopedExportKinds), and paging its
// neighbors with scope=database never surfaces the code node planted right
// next to it. The code edge sorts before the database edge and the request is
// limited to one result, reproducing the monorepo failure where filtering a
// generic page after pagination made the database child disappear.
func TestSubgraphAndNeighborsDatabaseScopeStayWithinDatabaseKinds(t *testing.T) {
	store, err := semanticmemory.Open(filepath.Join(t.TempDir(), "graph.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()

	table, err := store.UpsertGraphNode(ctx, semanticmemory.GraphNode{ID: "demo|table:public.users", Namespace: "demo", Kind: "table", Name: "public.users"})
	if err != nil {
		t.Fatal(err)
	}
	column, err := store.UpsertGraphNode(ctx, semanticmemory.GraphNode{ID: "demo|column:public.users.id", Namespace: "demo", Kind: "column", Name: "public.users.id"})
	if err != nil {
		t.Fatal(err)
	}
	fn, err := store.UpsertGraphNode(ctx, semanticmemory.GraphNode{ID: "demo|func:main", Namespace: "demo", Kind: semanticmemory.GraphNodeFunction, Name: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertGraphEdge(ctx, semanticmemory.GraphEdge{ID: "demo|z-database", Namespace: "demo", SourceID: table.ID, TargetID: column.ID, Kind: semanticmemory.GraphEdgeContains, Confidence: semanticmemory.GraphConfidenceExtracted}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertGraphEdge(ctx, semanticmemory.GraphEdge{ID: "demo|a-code", Namespace: "demo", SourceID: table.ID, TargetID: fn.ID, Kind: semanticmemory.GraphEdgeUses, Confidence: semanticmemory.GraphConfidenceExtracted}); err != nil {
		t.Fatal(err)
	}
	if err := store.RefreshGraphDegrees(ctx, "demo"); err != nil {
		t.Fatal(err)
	}

	api := NewAPI(func(_ context.Context, namespace string) (*knowledgegraph.Querier, func() error, error) {
		if namespace != "" && namespace != "demo" {
			return nil, nil, &notFoundError{namespace}
		}
		return knowledgegraph.NewQuerier(store, "demo"), func() error { return nil }, nil
	})

	subgraph := requestJSON(t, api, "/api/v1/subgraph?focus="+table.ID+"&depth=1&scope=database")
	graph := subgraph["graph"].(map[string]any)
	nodes := graph["nodes"].([]any)
	sawColumn := false
	for _, n := range nodes {
		kind := n.(map[string]any)["kind"].(string)
		if kind == semanticmemory.GraphNodeFunction {
			t.Fatalf("scope=database subgraph leaked a function node")
		}
		if kind == "column" {
			sawColumn = true
		}
	}
	if !sawColumn {
		t.Fatal("scope=database subgraph for a table did not include its column")
	}

	neighbors := requestJSON(t, api, "/api/v1/neighbors?focus="+table.ID+"&limit=1&scope=database")
	neighborGraph := neighbors["graph"].(map[string]any)
	sawNeighborColumn := false
	for _, n := range neighborGraph["nodes"].([]any) {
		kind := n.(map[string]any)["kind"].(string)
		if kind == semanticmemory.GraphNodeFunction {
			t.Fatal("scope=database neighbors leaked a function node")
		}
		if kind == "column" {
			sawNeighborColumn = true
		}
	}
	if !sawNeighborColumn {
		t.Fatal("scope=database neighbors paginated before filtering and lost the column relationship")
	}

	// Without scope=database, the same first page still follows the generic
	// ordering and includes the function rather than the later column edge.
	mixedNeighbors := requestJSON(t, api, "/api/v1/neighbors?focus="+table.ID+"&limit=1")
	mixedGraph := mixedNeighbors["graph"].(map[string]any)
	sawFunction := false
	for _, n := range mixedGraph["nodes"].([]any) {
		if n.(map[string]any)["kind"].(string) == semanticmemory.GraphNodeFunction {
			sawFunction = true
		}
	}
	if !sawFunction {
		t.Fatal("mixed-mode neighbors should still include the function node")
	}
}

// TestDatabaseScopeAPIReturnsForeignKeysBeyondContainmentPages guards the
// regression where the viewer's "filter by Database only showed only the
// table, no relationships": the database-scoped neighbors and subgraph
// endpoints must surface table-to-table foreign_key edges even when the
// focus's first mixed page is dominated by containment edges.
func TestDatabaseScopeAPIReturnsForeignKeysBeyondContainmentPages(t *testing.T) {
	store, err := semanticmemory.Open(filepath.Join(t.TempDir(), "graph.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()

	upsertNode := func(id, kind, name string) semanticmemory.GraphNode {
		node, err := store.UpsertGraphNode(ctx, semanticmemory.GraphNode{ID: "dbapi|" + id, Namespace: "dbapi", Kind: kind, Name: name})
		if err != nil {
			t.Fatalf("upsert node %s: %v", id, err)
		}
		return node
	}
	upsertEdge := func(id string, source, target semanticmemory.GraphNode, kind string) {
		if _, err := store.UpsertGraphEdge(ctx, semanticmemory.GraphEdge{ID: "dbapi|" + id, Namespace: "dbapi", SourceID: source.ID, TargetID: target.ID, Kind: kind, Confidence: semanticmemory.GraphConfidenceExtracted}); err != nil {
			t.Fatalf("upsert edge %s: %v", id, err)
		}
	}

	component := upsertNode("component:app", semanticmemory.GraphNodeComponent, "app")
	file := upsertNode("file:app/main.go", semanticmemory.GraphNodeFile, "app/main.go")
	schema := upsertNode("schema:public", "schema", "public")
	users := upsertNode("table:public.users", "table", "public.users")
	orders := upsertNode("table:public.orders", "table", "public.orders")
	upsertEdge("b-component-file", component, file, semanticmemory.GraphEdgeContains)
	upsertEdge("b-component-users", component, users, semanticmemory.GraphEdgeContains)
	upsertEdge("b-schema-users", schema, users, semanticmemory.GraphEdgeContains)
	upsertEdge("b-schema-orders", schema, orders, semanticmemory.GraphEdgeContains)
	upsertEdge("a-fk-orders-users", orders, users, "foreign_key")
	// Containment edges dominate the focus's first mixed page (limit 160).
	for i := 0; i < 170; i++ {
		column := upsertNode(fmt.Sprintf("column:public.users.c%03d", i), "column", fmt.Sprintf("public.users.c%03d", i))
		upsertEdge(fmt.Sprintf("c-users-col%03d", i), users, column, semanticmemory.GraphEdgeContains)
	}
	if err := store.RefreshGraphDegrees(ctx, "dbapi"); err != nil {
		t.Fatal(err)
	}

	api := NewAPI(func(_ context.Context, namespace string) (*knowledgegraph.Querier, func() error, error) {
		if namespace != "" && namespace != "dbapi" {
			return nil, nil, &notFoundError{namespace}
		}
		return knowledgegraph.NewQuerier(store, "dbapi"), func() error { return nil }, nil
	})

	countForeignKeys := func(graph map[string]any) int {
		count := 0
		for _, e := range graph["edges"].([]any) {
			if e.(map[string]any)["kind"] == "foreign_key" {
				count++
			}
		}
		return count
	}

	neighbors := requestJSON(t, api, "/api/v1/neighbors?focus="+users.ID+"&limit=160&scope=database")
	if got := countForeignKeys(neighbors["graph"].(map[string]any)); got != 1 {
		t.Fatalf("scope=database neighbors foreign_key edges = %d, want 1", got)
	}

	subgraph := requestJSON(t, api, "/api/v1/subgraph?focus="+component.ID+"&depth=2&scope=database")
	subgraphGraph := subgraph["graph"].(map[string]any)
	if got := countForeignKeys(subgraphGraph); got != 1 {
		t.Fatalf("scope=database subgraph foreign_key edges = %d, want 1", got)
	}
	for _, n := range subgraphGraph["nodes"].([]any) {
		if n.(map[string]any)["kind"] == semanticmemory.GraphNodeFile {
			t.Fatal("scope=database subgraph leaked a file node")
		}
	}
}

func requestJSON(t *testing.T, api http.Handler, path string) map[string]any {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, path, nil)
	w := httptest.NewRecorder()
	api.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d, body = %s", path, w.Code, w.Body.String())
	}
	var out map[string]any
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

type notFoundError struct{ namespace string }

func (e *notFoundError) Error() string { return "namespace not found: " + e.namespace }

func TestScopedSearchAndMarkdownReader(t *testing.T) {
	store, err := semanticmemory.Open(filepath.Join(t.TempDir(), "graph.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, n := range []semanticmemory.GraphNode{
		{ID: "demo|file:docs/notes.md", Kind: "document", Name: "shared notes", Path: "docs/notes.md", Content: "# Heading\n\n**shared prose**\n\n<script>unsafe()</script>\n\n## Last heading"},
		{ID: "demo|fn", Kind: "function", Name: "shared"},
		{ID: "demo|table", Kind: "table", Name: "shared"},
	} {
		n.Namespace = "demo"
		if _, err := store.UpsertGraphNode(context.Background(), n); err != nil {
			t.Fatal(err)
		}
	}
	api := NewAPI(func(context.Context, string) (*knowledgegraph.Querier, func() error, error) {
		return knowledgegraph.NewQuerier(store, "demo"), func() error { return nil }, nil
	})
	for scope, kind := range map[string]string{"guidance": "document", "code": "function", "database": "table"} {
		nodes := requestJSON(t, api, "/api/v1/search?q=shared&limit=1&scope="+scope)["nodes"].([]any)
		if len(nodes) != 1 || nodes[0].(map[string]any)["kind"] != kind {
			t.Fatalf("%s search returned %v", scope, nodes)
		}
	}
	docs := requestJSON(t, api, "/api/v1/overview?scope=guidance")["nodes"].([]any)
	if len(docs) != 1 || docs[0].(map[string]any)["path"] != "docs/notes.md" {
		t.Fatalf("guidance overview returned %v", docs)
	}
	html := requestJSON(t, api, "/api/v1/document?node_id=file:docs/notes.md")["html"].(string)
	if !strings.Contains(html, "<strong>shared prose</strong>") || !strings.Contains(html, "<h2>Last heading</h2>") || strings.Contains(html, "<script>") {
		t.Fatalf("unexpected rendered Markdown: %s", html)
	}
}
