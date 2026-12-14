package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeDraftEngine is an in-memory destination engine speaking the GraphQL calls apito sync makes:
// live schema (empty), versioning status, draft preview, add model, upsert field. Hooks let a
// test play "another client" staging into the same draft.
type fakeDraftEngine struct {
	mu           sync.Mutex
	models       map[string][]string // model -> field identifiers (draft)
	order        []string
	ops          int
	mutations    []string
	statusCalls  int
	onMutation   func(e *fakeDraftEngine, n int) // after the n-th mutation from the CLI
	onStatusCall func(e *fakeDraftEngine, n int) // before answering the n-th status query
}

func newFakeDraftEngine() *fakeDraftEngine {
	return &fakeDraftEngine{models: map[string][]string{}}
}

// stage adds a draft field like the engine: refuse a duplicate identifier in the same model.
func (e *fakeDraftEngine) stage(model, identifier string) error {
	for _, f := range e.models[model] {
		if f == identifier {
			return fmt.Errorf("stage schema mutation: a field with identifier %q already exists in draft", identifier)
		}
	}
	e.models[model] = append(e.models[model], identifier)
	e.ops++
	return nil
}

func (e *fakeDraftEngine) addModel(name string) {
	if _, ok := e.models[name]; !ok {
		e.models[name] = nil
		e.order = append(e.order, name)
	}
	e.ops++
}

func (e *fakeDraftEngine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var req struct {
		Query     string                 `json:"query"`
		Variables map[string]interface{} `json:"variables"`
	}
	_ = json.Unmarshal(body, &req)
	e.mu.Lock()
	defer e.mu.Unlock()

	reply := func(data interface{}, gqlErr error) {
		out := map[string]interface{}{"data": data}
		if gqlErr != nil {
			out["errors"] = []map[string]string{{"message": gqlErr.Error()}}
		}
		_ = json.NewEncoder(w).Encode(out)
	}
	q := req.Query
	switch {
	case strings.Contains(q, "projectModelsInfo"):
		reply(map[string]interface{}{"projectModelsInfo": []interface{}{}}, nil)
	case strings.Contains(q, "schemaVersioningStatus"):
		e.statusCalls++
		if e.onStatusCall != nil {
			e.onStatusCall(e, e.statusCalls)
		}
		csID := ""
		if e.ops > 0 {
			csID = "cs1"
		}
		reply(map[string]interface{}{"schemaVersioningStatus": map[string]interface{}{
			"enabled": true, "active_version": 1, "has_draft": e.ops > 0,
			"changeset_id": csID, "changeset_status": "draft", "pending_operations": e.ops,
		}}, nil)
	case strings.Contains(q, "schemaPreview"):
		var models []map[string]interface{}
		for _, name := range e.order {
			var fields []map[string]interface{}
			for _, f := range e.models[name] {
				fields = append(fields, map[string]interface{}{"identifier": f, "label": f, "field_type": "text", "input_type": "string"})
			}
			models = append(models, map[string]interface{}{"name": name, "fields": fields})
		}
		raw, _ := json.Marshal(map[string]interface{}{"models": models})
		reply(map[string]interface{}{"schemaPreview": string(raw)}, nil)
	case strings.Contains(q, "mutation AddModel"):
		name, _ := req.Variables["name"].(string)
		e.addModel(name)
		e.mutations = append(e.mutations, name)
		reply(map[string]interface{}{"addModelToProject": []interface{}{map[string]interface{}{"name": name}}}, nil)
		if e.onMutation != nil {
			e.onMutation(e, len(e.mutations))
		}
	case strings.Contains(q, "mutation UpsertField"):
		model, _ := req.Variables["model_name"].(string)
		label, _ := req.Variables["field_label"].(string)
		id := strings.ToLower(label)
		e.mutations = append(e.mutations, model+"."+id)
		err := e.stage(model, id)
		reply(map[string]interface{}{"upsertFieldToModel": map[string]interface{}{"identifier": id, "label": label}}, err)
		if e.onMutation != nil {
			e.onMutation(e, len(e.mutations))
		}
	default:
		reply(nil, fmt.Errorf("fake engine: unhandled query %q", q))
	}
}

func warehouseSource() []SyncModel {
	f := func(id string) SyncField {
		return SyncField{Identifier: id, Label: id, FieldType: "text", InputType: "string"}
	}
	return []SyncModel{{Name: "warehouse", Fields: []SyncField{f("code"), f("name"), f("phone"), f("zone")}}}
}

func syncAgainst(t *testing.T, e *fakeDraftEngine) error {
	t.Helper()
	srv := httptest.NewServer(e)
	t.Cleanup(srv.Close)
	to := &SyncGraphQLClient{SystemClient: *newSystemClient(srv.URL, "test-token", 5)}
	endpoints := SyncEndpoints{ToAccount: "fake", ToURL: srv.URL}
	return runSchemaSyncFromModels(warehouseSource(), to, endpoints, false, true, false)
}

func TestSchemaSyncE2E_cleanRun(t *testing.T) {
	e := newFakeDraftEngine()
	if err := syncAgainst(t, e); err != nil {
		t.Fatalf("clean sync: %v", err)
	}
	if got := strings.Join(e.models["warehouse"], ","); got != "code,name,phone,zone" {
		t.Fatalf("draft fields = %s", got)
	}
}

// Another client stages warehouse.phone while the sync runs (the Shilpo pattern). The sync must
// stop at the collision and send nothing after it.
func TestSchemaSyncE2E_secondWriterMidRunStops(t *testing.T) {
	e := newFakeDraftEngine()
	e.onMutation = func(e *fakeDraftEngine, n int) {
		if n == 2 { // after "warehouse" + "warehouse.code"
			_ = e.stage("warehouse", "phone")
		}
	}
	err := syncAgainst(t, e)
	if err == nil || !strings.Contains(err.Error(), "stopped after 4 of 5") || !strings.Contains(err.Error(), "another client") {
		t.Fatalf("err = %v", err)
	}
	if got := strings.Join(e.mutations, ","); got != "warehouse,warehouse.code,warehouse.name,warehouse.phone" {
		t.Fatalf("CLI sent %s; nothing may be sent after the collision", got)
	}
	for _, f := range e.models["warehouse"] {
		if f == "zone" {
			t.Fatal("zone was sent after the stop")
		}
	}
}

// The draft changes between planning and apply: nothing may be sent.
func TestSchemaSyncE2E_draftChangedBeforeApplySendsNothing(t *testing.T) {
	e := newFakeDraftEngine()
	e.onStatusCall = func(e *fakeDraftEngine, n int) {
		if n == 2 { // the pre-apply re-check
			e.addModel("warehouse")
		}
	}
	err := syncAgainst(t, e)
	if err == nil || !strings.Contains(err.Error(), "destination draft changed before apply") {
		t.Fatalf("err = %v", err)
	}
	if len(e.mutations) != 0 {
		t.Fatalf("sent %v; nothing may be sent when the draft moved", e.mutations)
	}
}

// Another client stages a field the plan doesn't touch (no collision): the run completes but the
// summary must flag the foreign ops. We assert via the status math the summary uses.
func TestSchemaSyncE2E_foreignOpsWithoutCollisionStillComplete(t *testing.T) {
	e := newFakeDraftEngine()
	e.onMutation = func(e *fakeDraftEngine, n int) {
		if n == 1 {
			_ = e.stage("warehouse", "manager_name")
		}
	}
	if err := syncAgainst(t, e); err != nil {
		t.Fatalf("sync: %v", err)
	}
	if e.ops != 6 { // 1 model + 4 own fields + 1 foreign
		t.Fatalf("ops = %d", e.ops)
	}
	start := &SchemaVersioningStatus{Enabled: true}
	now := &SchemaVersioningStatus{Enabled: true, ChangesetID: "cs1", PendingOperations: e.ops}
	results := make([]SyncTaskResult, 5)
	for i := range results {
		results[i] = SyncTaskResult{Task: SyncTask{Change: addField("warehouse", fmt.Sprint(i))}, Status: taskPassed}
	}
	if got := foreignDraftOps(start, now, results); got != 1 {
		t.Fatalf("foreign ops = %d, want 1", got)
	}
}
