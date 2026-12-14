package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// fakeSyncRunner records applied tasks and returns scripted errors / draft contents.
type fakeSyncRunner struct {
	applied   []string
	errFor    map[string]error // key: model.path
	draft     []SyncModel
	draftErr  error
	afterCall func(n int)
}

func (f *fakeSyncRunner) Apply(task SyncTask) error {
	key := task.Change.Model
	if task.Change.Field != nil {
		key += "." + fieldSyncKey(*task.Change.Field)
	}
	f.applied = append(f.applied, key)
	if f.afterCall != nil {
		f.afterCall(len(f.applied))
	}
	return f.errFor[key]
}

func (f *fakeSyncRunner) DraftModels() ([]SyncModel, error) { return f.draft, f.draftErr }

func addModel(model string) SchemaChange {
	return SchemaChange{Kind: ChangeAddModel, Model: model}
}

func addField(model, path string) SchemaChange {
	parts := strings.Split(path, ".")
	f := &SyncField{Identifier: parts[len(parts)-1], Label: parts[len(parts)-1], FieldType: "text", Path: path}
	if len(parts) > 1 {
		f.ParentField = parts[len(parts)-2]
	}
	return SchemaChange{Kind: ChangeAddField, Model: model, Field: f}
}

func addRelation(model, to string) SchemaChange {
	return SchemaChange{Kind: ChangeAddConnection, Model: model, Connection: &SyncConnection{Model: to, Relation: "has_many", Type: "forward"}}
}

func alreadyInDraft(id string) error {
	return fmt.Errorf("graphql errors: stage schema mutation: a field with identifier %q already exists in draft", id)
}

func statusCounts(results []SyncTaskResult) map[taskStatus]int {
	out := map[taskStatus]int{}
	for _, r := range results {
		out[r.Status]++
	}
	return out
}

// The Shilpo run: another client staged warehouse fields mid-sync. The CLI must stop at the
// first collision instead of failing 33 fields and mixing two sources.
func TestRunSyncTasks_stopsWhenAnotherClientStagedTheField(t *testing.T) {
	tasks := buildSyncTasks([]SchemaChange{
		addModel("warehouse"),
		addField("warehouse", "name"),
		addField("warehouse", "code"),
		addField("warehouse", "phone"),
		addRelation("warehouse", "stock"),
	})
	runner := &fakeSyncRunner{
		errFor: map[string]error{"warehouse.code": alreadyInDraft("code")},
		draft: []SyncModel{{Name: "warehouse", Fields: []SyncField{
			{Identifier: "name", FieldType: "text"}, {Identifier: "code", FieldType: "text"},
		}}},
	}
	results, reason := runSyncTasksWith(runner, SyncEndpoints{}, tasks, nil, syncRunOptions{})

	if !strings.Contains(reason, "another client") || !strings.Contains(reason, `"code"`) {
		t.Fatalf("stop reason = %q", reason)
	}
	// buildSyncTasks sorts fields: warehouse, code, name, phone, then the relation.
	if got := strings.Join(runner.applied, ","); got != "warehouse,warehouse.code" {
		t.Fatalf("applied %s; nothing may be sent after the collision", got)
	}
	c := statusCounts(results)
	if c[taskPassed] != 1 || c[taskFailed] != 1 || c[taskPending] != 3 {
		t.Fatalf("counts = %v", c)
	}
	for _, r := range results[2:] {
		if r.Message != notAttemptedMessage || r.Task.Change.Kind == "" {
			t.Fatalf("unsent task must keep its change and say not attempted: %+v", r)
		}
	}
}

// The engine's nested-parent false positive (field not really in the draft at that path) keeps
// the old behaviour: that one task fails and the run continues.
func TestRunSyncTasks_nestedFalsePositiveContinues(t *testing.T) {
	tasks := buildSyncTasks([]SchemaChange{
		addModel("tenant"),
		addField("tenant", "address"),
		addField("tenant", "address.area"),
		addField("tenant", "phone"),
	})
	runner := &fakeSyncRunner{
		errFor: map[string]error{"tenant.address.area": alreadyInDraft("area")},
		// Draft has "area" at the root, not under address.
		draft: []SyncModel{{Name: "tenant", Fields: []SyncField{{Identifier: "area"}, {Identifier: "address", SubFieldInfo: []SyncField{}}}}},
	}
	results, reason := runSyncTasksWith(runner, SyncEndpoints{}, tasks, nil, syncRunOptions{})
	if reason != "" {
		t.Fatalf("unexpected stop: %q", reason)
	}
	if len(runner.applied) != 4 {
		t.Fatalf("applied %v; the run must continue past a false positive", runner.applied)
	}
	if c := statusCounts(results); c[taskFailed] != 1 || c[taskPassed] != 3 {
		t.Fatalf("counts = %v", c)
	}
}

func TestRunSyncTasks_draftReadFailureDoesNotStop(t *testing.T) {
	tasks := buildSyncTasks([]SchemaChange{addModel("worker"), addField("worker", "name"), addField("worker", "phone")})
	runner := &fakeSyncRunner{
		errFor:   map[string]error{"worker.name": alreadyInDraft("name")},
		draftErr: errors.New("timeout"),
	}
	_, reason := runSyncTasksWith(runner, SyncEndpoints{}, tasks, nil, syncRunOptions{})
	if reason != "" || len(runner.applied) != 3 {
		t.Fatalf("reason=%q applied=%v", reason, runner.applied)
	}
}

// Ctrl-C: finish the change in flight, send nothing more, report the rest as not attempted.
func TestRunSyncTasks_ctrlCStopsAfterChangeInFlight(t *testing.T) {
	tasks := buildSyncTasks([]SchemaChange{
		addModel("worker"),
		addField("worker", "name"),
		addField("worker", "phone"),
		addRelation("worker", "worker_transaction"),
	})
	stop := make(chan struct{})
	runner := &fakeSyncRunner{afterCall: func(n int) {
		if n == 2 {
			close(stop) // Ctrl-C arrives while the 2nd change is in flight
		}
	}}
	results, reason := runSyncTasksWith(runner, SyncEndpoints{}, tasks, nil, syncRunOptions{Stop: stop})
	if reason != "stopped by Ctrl-C" {
		t.Fatalf("reason = %q", reason)
	}
	if len(runner.applied) != 2 {
		t.Fatalf("applied %v; must stop after the change in flight", runner.applied)
	}
	if c := statusCounts(results); c[taskPassed] != 2 || c[taskPending] != 2 {
		t.Fatalf("counts = %v", c)
	}

	err := summarizeSyncResults(SyncEndpoints{ToAccount: "udbhabon"}, results, reason, 0)
	if err == nil || !strings.Contains(err.Error(), "stopped after 2 of 4") {
		t.Fatalf("summary err = %v", err)
	}
}

func TestSummarizeSyncResults_cleanRunStillSucceeds(t *testing.T) {
	tasks := buildSyncTasks([]SchemaChange{addModel("stock"), addField("stock", "qty")})
	results, reason := runSyncTasksWith(&fakeSyncRunner{}, SyncEndpoints{}, tasks, nil, syncRunOptions{})
	if reason != "" {
		t.Fatalf("reason = %q", reason)
	}
	if err := summarizeSyncResults(SyncEndpoints{}, results, reason, 0); err != nil {
		t.Fatalf("clean run returned %v", err)
	}
}

func TestDraftChangedSincePlan(t *testing.T) {
	planned := &SchemaVersioningStatus{Enabled: true, ChangesetID: "cs1", PendingOperations: 10}
	cases := []struct {
		name    string
		planned *SchemaVersioningStatus
		now     *SchemaVersioningStatus
		changed bool
	}{
		{"unchanged", planned, &SchemaVersioningStatus{Enabled: true, ChangesetID: "cs1", PendingOperations: 10}, false},
		{"ops added", planned, &SchemaVersioningStatus{Enabled: true, ChangesetID: "cs1", PendingOperations: 12}, true},
		{"draft replaced", planned, &SchemaVersioningStatus{Enabled: true, ChangesetID: "cs2", PendingOperations: 10}, true},
		{"draft appeared", &SchemaVersioningStatus{Enabled: true}, &SchemaVersioningStatus{Enabled: true, ChangesetID: "cs9", PendingOperations: 3}, true},
		{"versioning off", &SchemaVersioningStatus{}, &SchemaVersioningStatus{PendingOperations: 3}, false},
		{"status unknown", nil, &SchemaVersioningStatus{Enabled: true}, false},
	}
	for _, tc := range cases {
		if got := draftChangedSincePlan(tc.planned, tc.now) != ""; got != tc.changed {
			t.Errorf("%s: changed = %v, want %v", tc.name, got, tc.changed)
		}
	}
}

func TestForeignDraftOps(t *testing.T) {
	passed := func(n int) []SyncTaskResult {
		out := make([]SyncTaskResult, n)
		for i := range out {
			out[i] = SyncTaskResult{Task: SyncTask{Change: addField("m", fmt.Sprintf("f%d", i))}, Status: taskPassed}
		}
		return out
	}
	start := &SchemaVersioningStatus{Enabled: true, ChangesetID: "", PendingOperations: 0}
	if got := foreignDraftOps(start, &SchemaVersioningStatus{Enabled: true, ChangesetID: "cs", PendingOperations: 5}, passed(5)); got != 0 {
		t.Fatalf("own ops only: got %d", got)
	}
	if got := foreignDraftOps(start, &SchemaVersioningStatus{Enabled: true, ChangesetID: "cs", PendingOperations: 38}, passed(5)); got != 33 {
		t.Fatalf("33 foreign ops: got %d", got)
	}
	existing := &SchemaVersioningStatus{Enabled: true, ChangesetID: "cs", PendingOperations: 7}
	if got := foreignDraftOps(existing, &SchemaVersioningStatus{Enabled: true, ChangesetID: "cs", PendingOperations: 9}, passed(2)); got != 0 {
		t.Fatalf("existing draft + own ops: got %d", got)
	}
	if got := foreignDraftOps(nil, &SchemaVersioningStatus{PendingOperations: 99}, nil); got != 0 {
		t.Fatalf("unknown start status must not warn: got %d", got)
	}
}
