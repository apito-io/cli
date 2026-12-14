package main

import (
	"fmt"
	"sort"
	"strings"
)

type taskStatus int

const (
	taskPending taskStatus = iota
	taskRunning
	taskPassed
	taskFailed
	taskSkipped
)

type SyncTask struct {
	Index          int
	Change         SchemaChange
	RequiredModels []string
}

type SyncTaskResult struct {
	Task    SyncTask
	Status  taskStatus
	Message string
}

func taskStatusIcon(status taskStatus) string {
	switch status {
	case taskPending:
		return "[ ]"
	case taskRunning:
		return "[~]"
	case taskPassed:
		return Green + "[✓]" + Reset
	case taskFailed:
		return Red + "[✗]" + Reset
	case taskSkipped:
		return Yellow + "[−]" + Reset
	default:
		return "[ ]"
	}
}

func buildSyncTasks(changes []SchemaChange) []SyncTask {
	var modelAdds, modelUpdates, fieldChanges, fieldDeletes, connChanges []SchemaChange
	for _, ch := range changes {
		switch ch.Kind {
		case ChangeAddModel:
			modelAdds = append(modelAdds, ch)
		case ChangeUpdateModel:
			modelUpdates = append(modelUpdates, ch)
		case ChangeAddField, ChangeUpdateField:
			fieldChanges = append(fieldChanges, ch)
		case ChangeDeleteField:
			fieldDeletes = append(fieldDeletes, ch)
		case ChangeAddConnection, ChangeUpdateConnection:
			connChanges = append(connChanges, ch)
		}
	}

	sort.Slice(modelAdds, func(i, j int) bool {
		return strings.ToLower(modelAdds[i].Model) < strings.ToLower(modelAdds[j].Model)
	})
	sort.Slice(modelUpdates, func(i, j int) bool {
		return strings.ToLower(modelUpdates[i].Model) < strings.ToLower(modelUpdates[j].Model)
	})

	// Depth-first ancestry: parents before children for adds/updates.
	// Alphabetical ParentField wrongly stages label_id (parent=test_label_results)
	// before test_label_results itself (parent=tests).
	sortFieldChangesByDepth := func(list []SchemaChange, deepestFirst bool) {
		sort.SliceStable(list, func(i, j int) bool {
			a, b := list[i], list[j]
			if !strings.EqualFold(a.Model, b.Model) {
				return strings.ToLower(a.Model) < strings.ToLower(b.Model)
			}
			aDepth, bDepth := 0, 0
			aSerial, bSerial := 0, 0
			aKey, bKey := "", ""
			if a.Field != nil {
				aDepth = fieldPathDepth(*a.Field)
				aSerial = a.Field.Serial
				aKey = fieldSyncKey(*a.Field)
			}
			if b.Field != nil {
				bDepth = fieldPathDepth(*b.Field)
				bSerial = b.Field.Serial
				bKey = fieldSyncKey(*b.Field)
			}
			if aDepth != bDepth {
				if deepestFirst {
					return aDepth > bDepth
				}
				return aDepth < bDepth
			}
			if aSerial != bSerial {
				return aSerial < bSerial
			}
			return aKey < bKey
		})
	}
	sortFieldChangesByDepth(fieldChanges, false)
	sortFieldChangesByDepth(fieldDeletes, true)

	sort.Slice(connChanges, func(i, j int) bool {
		a, b := connChanges[i], connChanges[j]
		if !strings.EqualFold(a.Model, b.Model) {
			return strings.ToLower(a.Model) < strings.ToLower(b.Model)
		}
		ak, bk := "", ""
		if a.Connection != nil {
			ak = a.Connection.Model
		}
		if b.Connection != nil {
			bk = b.Connection.Model
		}
		return strings.ToLower(ak) < strings.ToLower(bk)
	})

	// Deletes last: additive work first, then remove destination-only fields.
	// Common-flag updates sit after creates so a re-synced model can be classified
	// before field work when both appear in one plan (unlikely but safe).
	ordered := append(append(append(append(modelAdds, modelUpdates...), fieldChanges...), connChanges...), fieldDeletes...)
	tasks := make([]SyncTask, len(ordered))
	for i, ch := range ordered {
		tasks[i] = SyncTask{
			Index:          i,
			Change:         ch,
			RequiredModels: requiredModelsForChange(ch),
		}
	}
	return tasks
}

func requiredModelsForChange(ch SchemaChange) []string {
	switch ch.Kind {
	case ChangeAddModel:
		return nil
	case ChangeUpdateModel:
		return []string{strings.ToLower(ch.Model)}
	case ChangeAddField, ChangeUpdateField, ChangeDeleteField:
		return []string{strings.ToLower(ch.Model)}
	case ChangeAddConnection, ChangeUpdateConnection:
		if ch.Connection == nil {
			return []string{strings.ToLower(ch.Model)}
		}
		return []string{strings.ToLower(ch.Model), strings.ToLower(ch.Connection.Model)}
	default:
		return nil
	}
}

func isIdempotentDraftError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	// Only model create is safe to treat as soft-success. Field "already exists
	// in draft" can be a false positive when parent_field resolves to the wrong
	// nested group (same identifier at two depths).
	return strings.Contains(msg, "model ") && strings.Contains(msg, "already exists in draft")
}

// isDraftStagedDespiteSyncError treats pro staging as success when the draft was
// persisted locally but Litestream/replica backup sync failed on the server.
// The engine returns this as a GraphQL error even though the draft is correct.
func isDraftStagedDespiteSyncError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "draft staged locally") ||
		strings.Contains(msg, "draft updated locally") ||
		strings.Contains(msg, "draft created locally") ||
		(strings.Contains(msg, "system sync failed") && strings.Contains(msg, "replica sync"))
}

// isSchemaApplyTimeout is returned when the HTTP client gives up waiting for
// headers. The mutation often still completes and stages the draft
// (Litestream wait can exceed the old 30s default).
func isSchemaApplyTimeout(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "context deadline exceeded") ||
		strings.Contains(msg, "client.timeout exceeded") ||
		strings.Contains(msg, "timeout exceeded while awaiting headers")
}

func draftStageSuccessMessage(err error) string {
	if isIdempotentDraftError(err) {
		return "already staged in draft"
	}
	if isDraftStagedDespiteSyncError(err) {
		return "staged in draft (server backup sync deferred)"
	}
	if isSchemaApplyTimeout(err) {
		return "request timed out — verify draft in Console (mutation often still staged)"
	}
	return ""
}

func applySyncTask(client *SyncGraphQLClient, task SyncTask, srcMap map[string]SyncModel) error {
	ch := task.Change
	switch ch.Kind {
	case ChangeAddModel:
		src := srcMap[strings.ToLower(ch.Model)]
		return client.AddModel(ch.Model, src.SinglePage, ch.IsCommonModel || src.IsCommonModel)
	case ChangeUpdateModel:
		return client.UpdateModelCommon(ch.Model, ch.IsCommonModel)
	case ChangeAddField, ChangeUpdateField:
		if ch.Field == nil {
			return fmt.Errorf("missing field payload")
		}
		return client.UpsertField(ch.Model, *ch.Field, ch.Kind == ChangeUpdateField)
	case ChangeDeleteField:
		if ch.Field == nil {
			return fmt.Errorf("missing field payload")
		}
		return client.DeleteField(ch.Model, *ch.Field)
	case ChangeAddConnection, ChangeUpdateConnection:
		if ch.Connection == nil {
			return fmt.Errorf("missing connection payload")
		}
		conn := ch.Connection
		forward := strings.TrimSpace(conn.Relation)
		reverse := strings.TrimSpace(ch.ReverseType)
		if ch.Kind == ChangeUpdateConnection && forward != "" && reverse != "" &&
			relationStorageChanging(ch.CurrentForward, ch.CurrentReverse, forward, reverse) {
			return client.StageRelationTransition(ch.Model, conn.Model, ch.CurrentKnownAs, ch.CurrentForward, ch.CurrentReverse, forward, reverse)
		}
		if forward == "" {
			forward = "has_many"
		}
		if reverse == "" {
			reverse = "has_many"
		}
		return client.UpsertConnection(ch.Model, conn.Model, forward, reverse, conn.KnownAs)
	default:
		return fmt.Errorf("unsupported change kind %q", ch.Kind)
	}
}

// syncTaskRunner is the destination side of an apply run, split out so the loop is testable.
type syncTaskRunner interface {
	Apply(task SyncTask) error
	DraftModels() ([]SyncModel, error)
}

type graphqlSyncTaskRunner struct {
	client *SyncGraphQLClient
	srcMap map[string]SyncModel
}

func (r graphqlSyncTaskRunner) Apply(task SyncTask) error {
	return applySyncTask(r.client, task, r.srcMap)
}

func (r graphqlSyncTaskRunner) DraftModels() ([]SyncModel, error) {
	return r.client.SchemaPreviewModels("draft")
}

// syncRunOptions controls an apply run. Stop is closed (Ctrl-C) to finish the change in flight
// and send nothing more.
type syncRunOptions struct {
	Stop <-chan struct{}
}

const notAttemptedMessage = "not attempted"

func runSyncTasks(
	client *SyncGraphQLClient,
	endpoints SyncEndpoints,
	tasks []SyncTask,
	srcMap map[string]SyncModel,
	initialAvailable map[string]struct{},
	opts syncRunOptions,
) ([]SyncTaskResult, string) {
	return runSyncTasksWith(graphqlSyncTaskRunner{client: client, srcMap: srcMap}, endpoints, tasks, initialAvailable, opts)
}

// runSyncTasksWith applies tasks in order. It returns every task's result (unsent ones marked
// "not attempted") and a stop reason when the run ended early: Ctrl-C, or another client
// changing the destination draft mid-run (incident 2026-12-04, Shilpo).
func runSyncTasksWith(
	runner syncTaskRunner,
	endpoints SyncEndpoints,
	tasks []SyncTask,
	initialAvailable map[string]struct{},
	opts syncRunOptions,
) ([]SyncTaskResult, string) {
	fmt.Println()
	fmt.Printf("  APPLYING → %s (%s)\n", endpoints.ToAccount, endpoints.ToURL)
	fmt.Println("  ───────────────────────────────────────────────────────────────")

	results := make([]SyncTaskResult, len(tasks))
	for i, task := range tasks {
		results[i] = SyncTaskResult{Task: task, Status: taskPending, Message: notAttemptedMessage}
	}
	available := make(map[string]struct{}, len(initialAvailable))
	for k, v := range initialAvailable {
		available[k] = v
	}
	blocked := make(map[string]struct{})
	var deferredSyncCount int
	stopReason := ""

	for i, task := range tasks {
		if stopRequested(opts.Stop) {
			stopReason = "stopped by Ctrl-C"
			break
		}
		num := i + 1
		total := len(tasks)
		fmt.Printf("  [~] %d/%d  %s\n", num, total, formatSchemaChangeShort(task.Change))

		result := SyncTaskResult{Task: task, Status: taskPending}

		if skipReason := skipReasonForTask(task, available, blocked); skipReason != "" {
			result.Status = taskSkipped
			result.Message = skipReason
			fmt.Printf("  %s %d/%d  %s — %s\n", Yellow+"[−]"+Reset, num, total, formatSchemaChangeShort(task.Change), skipReason)
			results[i] = result
			continue
		}

		err := runner.Apply(task)
		if stageMsg := draftStageSuccessMessage(err); stageMsg != "" {
			result.Status = taskPassed
			result.Message = stageMsg
			if isDraftStagedDespiteSyncError(err) {
				deferredSyncCount++
			}
			markModelsAvailable(task, available)
			fmt.Printf("  %s %d/%d  %s — %s\n", Green+"[✓]"+Reset, num, total, formatSchemaChangeShort(task.Change), stageMsg)
			results[i] = result
			continue
		}
		if err != nil {
			result.Status = taskFailed
			result.Message = err.Error()
			if task.Change.Kind == ChangeAddModel {
				blocked[strings.ToLower(task.Change.Model)] = struct{}{}
			}
			// The plan was diffed against live + draft, so a field that is now really in the draft
			// was staged by someone else after planning. Stop instead of mixing two sources.
			if reason := concurrentDraftChange(runner, task, err); reason != "" {
				result.Message = err.Error() + " — added by another client after this sync was planned"
				stopReason = reason
			}
			fmt.Printf("  %s %d/%d  %s — %s\n", Red+"[✗]"+Reset, num, total, formatSchemaChangeShort(task.Change), result.Message)
			results[i] = result
			if stopReason != "" {
				break
			}
			continue
		}

		result.Status = taskPassed
		markModelsAvailable(task, available)
		fmt.Printf("  %s %d/%d  %s\n", Green+"[✓]"+Reset, num, total, formatSchemaChangeShort(task.Change))
		results[i] = result
	}

	printSyncTaskSummary(results)
	if deferredSyncCount > 0 {
		print_warning(fmt.Sprintf(
			"%d change(s) staged in draft on the server; Litestream backup sync failed (missing .ltx sidecar). Draft is valid — publish from Console when ready. Deploy latest engine to clear backup warnings.",
			deferredSyncCount,
		))
	}
	return results, stopReason
}

func stopRequested(stop <-chan struct{}) bool {
	if stop == nil {
		return false
	}
	select {
	case <-stop:
		return true
	default:
		return false
	}
}

func isFieldAlreadyInDraftError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "a field with identifier") && strings.Contains(msg, "already exists in draft")
}

// concurrentDraftChange returns a stop reason when an add_field was refused because the field is
// really in the destination draft now. If the draft does not hold the field at that path, the
// error is the engine's nested-parent false positive and the run continues as before.
func concurrentDraftChange(runner syncTaskRunner, task SyncTask, err error) string {
	ch := task.Change
	if ch.Kind != ChangeAddField || ch.Field == nil || !isFieldAlreadyInDraftError(err) {
		return ""
	}
	draft, derr := runner.DraftModels()
	if derr != nil {
		return ""
	}
	path := fieldSyncKey(*ch.Field)
	if !draftHasFieldPath(draft, ch.Model, path) {
		return ""
	}
	return fmt.Sprintf(
		"the destination draft changed during the sync: field %q on %q was staged by another client (an agent, the Console, or another apito sync) after this plan was built. Stopped so the draft does not mix two sources",
		path, ch.Model,
	)
}

func draftHasFieldPath(models []SyncModel, modelName, path string) bool {
	path = strings.ToLower(strings.TrimSpace(path))
	for _, m := range models {
		if !strings.EqualFold(strings.TrimSpace(m.Name), strings.TrimSpace(modelName)) {
			continue
		}
		for _, f := range flattenModelFields(m) {
			if fieldSyncKey(f) == path {
				return true
			}
		}
	}
	return false
}

// draftChangedSincePlan compares the destination draft status the plan was built from with
// the status right before applying (the confirm prompt can wait for minutes).
func draftChangedSincePlan(planned, now *SchemaVersioningStatus) string {
	if planned == nil || now == nil || !planned.Enabled {
		return ""
	}
	switch {
	case planned.ChangesetID != now.ChangesetID:
		return fmt.Sprintf("the destination draft was replaced since the plan was built (changeset %q → %q)", planned.ChangesetID, now.ChangesetID)
	case planned.PendingOperations != now.PendingOperations:
		return fmt.Sprintf("the destination draft changed since the plan was built (%d → %d pending change(s))", planned.PendingOperations, now.PendingOperations)
	}
	return ""
}

// draftOpsStagedUpperBound is the most draft operations this run can have added: one per passed
// task. Soft successes may add none, so this only ever over-counts our own work.
func draftOpsStagedUpperBound(results []SyncTaskResult) int {
	n := 0
	for _, r := range results {
		if r.Status == taskPassed && !schemaChangeAppliesImmediately(r.Task.Change) {
			n++
		}
	}
	return n
}

// foreignDraftOps returns how many draft operations exist beyond this run's own work: proof that
// another client staged into the same draft during the run.
func foreignDraftOps(planned, now *SchemaVersioningStatus, results []SyncTaskResult) int {
	if planned == nil || now == nil || !planned.Enabled {
		return 0
	}
	base := planned.PendingOperations
	if planned.ChangesetID != "" && now.ChangesetID != planned.ChangesetID {
		base = 0
	}
	extra := now.PendingOperations - base - draftOpsStagedUpperBound(results)
	if extra < 0 {
		return 0
	}
	return extra
}

func skipReasonForTask(task SyncTask, available, blocked map[string]struct{}) string {
	for _, modelKey := range task.RequiredModels {
		if _, ok := blocked[modelKey]; ok {
			return fmt.Sprintf("skipped (%q unavailable)", modelKey)
		}
		if _, ok := available[modelKey]; !ok {
			return fmt.Sprintf("skipped (model %q not available)", modelKey)
		}
	}
	return ""
}

func markModelsAvailable(task SyncTask, available map[string]struct{}) {
	switch task.Change.Kind {
	case ChangeAddModel:
		available[strings.ToLower(task.Change.Model)] = struct{}{}
	case ChangeAddField, ChangeUpdateField:
		available[strings.ToLower(task.Change.Model)] = struct{}{}
	case ChangeAddConnection, ChangeUpdateConnection:
		available[strings.ToLower(task.Change.Model)] = struct{}{}
		if task.Change.Connection != nil {
			available[strings.ToLower(task.Change.Connection.Model)] = struct{}{}
		}
	}
}

func printSyncTaskSummary(results []SyncTaskResult) {
	var passed, failed, skipped, notAttempted int
	for _, r := range results {
		switch r.Status {
		case taskPassed:
			passed++
		case taskFailed:
			failed++
		case taskSkipped:
			skipped++
		case taskPending:
			notAttempted++
		}
	}

	fmt.Println()
	fmt.Println("  RESULTS")
	fmt.Println("  ───────────────────────────────────────────────────────────────")
	for i, r := range results {
		fmt.Printf("  %s %d/%d  %s", taskStatusIcon(r.Status), i+1, len(results), formatSchemaChangeShort(r.Task.Change))
		if r.Message != "" && r.Status != taskPassed {
			fmt.Printf(" — %s", r.Message)
		} else if r.Message == "already staged in draft" {
			fmt.Printf(" — %s", r.Message)
		}
		fmt.Println()
	}
	fmt.Println()
	print_status(fmt.Sprintf("Summary: %d passed, %d skipped, %d failed, %d not attempted", passed, skipped, failed, notAttempted))
}

func summarizeSyncResults(endpoints SyncEndpoints, results []SyncTaskResult, stopReason string, foreignOps int) error {
	var passed, failed, skipped, notAttempted, relationsNotAttempted int
	var firstFail *SyncTaskResult
	for i := range results {
		r := &results[i]
		switch r.Status {
		case taskPassed:
			passed++
		case taskFailed:
			failed++
			if firstFail == nil {
				firstFail = r
			}
		case taskSkipped:
			skipped++
		case taskPending:
			notAttempted++
			if r.Task.Change.Kind == ChangeAddConnection || r.Task.Change.Kind == ChangeUpdateConnection {
				relationsNotAttempted++
			}
		}
	}

	if passed > 0 {
		print_success(fmt.Sprintf("Applied %d schema change(s) to %s (%s).", passed, endpoints.ToAccount, endpoints.ToURL))
	}
	if stopReason != "" {
		print_error("Sync stopped early: " + stopReason + ".")
	}
	if foreignOps > 0 {
		print_warning(fmt.Sprintf(
			"The destination draft holds %d change(s) this run did not stage: another client (an agent, the Console, or another apito sync) staged into it at the same time. Review the draft before publishing.",
			foreignOps,
		))
	}
	if notAttempted > 0 {
		msg := fmt.Sprintf("%d change(s) were never sent", notAttempted)
		if relationsNotAttempted > 0 {
			msg += fmt.Sprintf(", including %d relation(s)", relationsNotAttempted)
		}
		print_warning(msg + ". The destination draft is incomplete: do not publish it. Make sure nothing else is staging, then re-run apito sync (it plans from the current draft and sends only what is missing).")
	}
	if failed > 0 && firstFail != nil {
		path := ""
		if firstFail.Task.Change.Field != nil {
			path = fieldSyncKey(*firstFail.Task.Change.Field)
		}
		print_error(fmt.Sprintf(
			"First failure at %d/%d: %s path=%q — %s",
			firstFail.Task.Index+1, len(results),
			formatSchemaChangeShort(firstFail.Task.Change), path, firstFail.Message,
		))
		print_status("Safe next: fix ordering/schema, discard empty/corrupt draft in Console if needed, re-sync.")
	}

	switch {
	case stopReason != "":
		printPostApplyReminder(results)
		return fmt.Errorf("schema sync to %s (%s) stopped after %d of %d change(s): %s", endpoints.ToAccount, endpoints.ToURL, len(results)-notAttempted, len(results), stopReason)
	case failed > 0:
		printPostApplyReminder(results)
		return fmt.Errorf("%d schema task(s) failed on %s (%s)", failed, endpoints.ToAccount, endpoints.ToURL)
	case passed == 0:
		print_warning("No schema changes were applied.")
		return nil
	}
	printPostApplyReminder(results)
	return nil
}
