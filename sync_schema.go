package main

import (
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
)

func runSchemaSync(fromClient, toClient *SyncGraphQLClient, endpoints SyncEndpoints, dryRun, autoYes, includeDeletes bool) error {
	print_step("Loading schema from source and destination...")
	sourceModels, err := fromClient.ProjectModelsInfo("")
	if err != nil {
		return fmt.Errorf("source schema (%s): %w", endpoints.FromURL, err)
	}
	return runSchemaSyncFromModels(sourceModels, toClient, endpoints, dryRun, autoYes, includeDeletes)
}

// runSchemaSyncFromModels diffs/applies a preloaded source model list (remote or filesystem Blueprint).
func runSchemaSyncFromModels(sourceModels []SyncModel, toClient *SyncGraphQLClient, endpoints SyncEndpoints, dryRun, autoYes, includeDeletes bool) error {
	if issues := validateSyncModels(sourceModels); len(issues) > 0 {
		print_error("Source schema validation failed.")
		fmt.Println(formatSchemaValidationReport(issues))
		return fmt.Errorf("source schema has %d validation issue(s); fix schema before sync", len(issues))
	}
	print_status("Source schema validation passed.")

	print_step("Loading destination schema...")
	destCtx, err := loadDestinationSchema(toClient)
	if err != nil {
		return fmt.Errorf("destination schema (%s): %w", endpoints.ToURL, err)
	}

	additiveDiffs := computeSchemaDiff(sourceModels, destCtx.Effective)
	deleteDiffs := computeSchemaDeleteDiff(sourceModels, destCtx.Effective)
	additiveChanges := flattenSchemaChanges(additiveDiffs)
	deleteChanges := flattenSchemaChanges(deleteDiffs)

	if len(additiveChanges) == 0 && len(deleteChanges) == 0 {
		print_success("Schemas are already in sync.")
		return nil
	}

	wantDeletes := includeDeletes
	if len(deleteChanges) > 0 && !includeDeletes {
		if autoYes || dryRun {
			// --yes and --dry-run never prompt or include destructive deletes unless --include-deletes is set.
			print_warning(fmt.Sprintf(
				"Found %d destination-only field(s) that would be deleted; skipped (pass --include-deletes to include).",
				len(deleteChanges),
			))
			wantDeletes = false
		} else {
			choice, err := selectSchemaDiffScope(len(additiveChanges), len(deleteChanges))
			if err != nil {
				return err
			}
			switch choice {
			case schemaDiffScopeCancel:
				print_warning("Schema sync cancelled.")
				return nil
			case schemaDiffScopeFull:
				wantDeletes = true
			case schemaDiffScopeDeletesOnly:
				wantDeletes = true
				additiveDiffs = nil
				additiveChanges = nil
			case schemaDiffScopeAdditive:
				wantDeletes = false
			}
		}
	}

	var diffs []ModelSchemaDiff
	if wantDeletes {
		diffs = mergeSchemaDiffs(additiveDiffs, deleteDiffs)
	} else {
		diffs = additiveDiffs
		if len(deleteChanges) > 0 {
			print_status(fmt.Sprintf(
				"Skipped %d destination-only field delete(s). Choose full diff next time or pass --include-deletes.",
				len(deleteChanges),
			))
		}
	}

	allChanges := flattenSchemaChanges(diffs)
	if len(allChanges) == 0 {
		print_success("Nothing to apply with the selected scope.")
		return nil
	}

	printSchemaSyncPlan(endpoints, diffs, &destCtx)
	print_status(fmt.Sprintf("Found %d change(s) across %d model(s).", len(allChanges), len(diffs)))

	selected, err := selectSchemaChanges(allChanges, autoYes || dryRun)
	if err != nil {
		return err
	}
	if len(selected) == 0 {
		print_warning("No schema changes selected.")
		return nil
	}

	selected, err = closeFieldDependencies(selected, allChanges)
	if err != nil {
		return err
	}
	if err := preflightNestedAddOrder(selected); err != nil {
		return err
	}

	if _, deletes := partitionSchemaChanges(selected); len(deletes) > 0 {
		print_warning(fmt.Sprintf(
			"%d selected change(s) delete fields on the destination (staged until Console publish).",
			len(deletes),
		))
	}

	if dryRun {
		printApplyConfirmationBlock(endpoints, selected)
		print_success(fmt.Sprintf("Dry run: would apply %d schema change(s).", len(selected)))
		return nil
	}

	if !autoYes {
		confirmed, err := confirmApplyToDestination(endpoints, selected)
		if err != nil {
			return err
		}
		if !confirmed {
			print_warning("Schema sync cancelled.")
			return nil
		}
	}

	srcMap := make(map[string]SyncModel)
	for _, m := range sourceModels {
		srcMap[strings.ToLower(m.Name)] = m
	}

	tasks := buildSyncTasks(selected)
	if err := preflightNestedAddOrder(selectedFromTasks(tasks)); err != nil {
		return err
	}

	// The plan is a diff against the destination draft as it was when loaded. If the draft moved
	// since (another agent, the Console, a second sync), applying this plan would collide.
	if destCtx.Status != nil {
		if now, err := toClient.SchemaVersioningStatus(); err == nil {
			if reason := draftChangedSincePlan(destCtx.Status, now); reason != "" {
				print_error(reason + ".")
				print_status("Nothing was sent. Make sure nothing else is staging into this project, then re-run apito sync.")
				return fmt.Errorf("destination draft changed before apply: %s", reason)
			}
		}
	}

	stop, release := interruptStopper()
	results, stopReason := runSyncTasks(toClient, endpoints, tasks, srcMap, effectiveModelNames(destCtx.Effective), syncRunOptions{Stop: stop})
	release()

	foreign := 0
	if destCtx.Status != nil {
		if now, err := toClient.SchemaVersioningStatus(); err == nil {
			foreign = foreignDraftOps(destCtx.Status, now, results)
		}
	}
	return summarizeSyncResults(endpoints, results, stopReason, foreign)
}

// interruptStopper turns the first Ctrl-C during apply into a graceful stop (finish the change
// in flight, send nothing more, print the summary). A second Ctrl-C quits at once.
func interruptStopper() (<-chan struct{}, func()) {
	stop := make(chan struct{})
	sigs := make(chan os.Signal, 2)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	done := make(chan struct{})
	go func() {
		select {
		case <-sigs:
			close(stop)
			fmt.Println()
			print_warning("Stopping after the change in flight. Nothing more will be sent; the summary follows. Press Ctrl-C again to quit now.")
		case <-done:
			return
		}
		select {
		case <-sigs:
			print_error("Quit before the summary. The destination draft is incomplete: check it in Console before publishing.")
			os.Exit(130)
		case <-done:
		}
	}()
	return stop, func() {
		signal.Stop(sigs)
		close(done)
	}
}

func selectedFromTasks(tasks []SyncTask) []SchemaChange {
	out := make([]SchemaChange, len(tasks))
	for i, t := range tasks {
		out[i] = t.Change
	}
	return out
}

func printPublishReminder() {
	fmt.Println()
	print_warning("Schema changes are staged as a draft — NOT published yet.")
	print_status("Review: Apito Console → Project Settings → Schema Changes")
	print_status("Confirm pending ops match the apply summary, then Publish manually.")
	print_status("Public API / tables update only after publish. CLI never auto-publishes.")
	print_status("After publish: re-run apito sync (dry) to confirm zero remaining drift.")
}

func printImmediateApplyReminder() {
	fmt.Println()
	print_status("is_common_model update applied immediately (no schema draft / publish).")
	print_status("Console → Schema Changes may stay empty — that is expected for this metadata op.")
	print_status("Re-run apito sync (dry) to confirm zero remaining drift.")
}

func printPostApplyReminder(results []SyncTaskResult) {
	draft, immediate := 0, 0
	for _, r := range results {
		if r.Status != taskPassed {
			continue
		}
		if schemaChangeAppliesImmediately(r.Task.Change) {
			immediate++
		} else {
			draft++
		}
	}
	switch {
	case draft > 0 && immediate > 0:
		printImmediateApplyReminder()
		printPublishReminder()
	case immediate > 0:
		printImmediateApplyReminder()
	case draft > 0:
		printPublishReminder()
	}
}
