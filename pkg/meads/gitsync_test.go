package meads

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func assertCurrentSnapshot(t *testing.T, rs *RefStore) OID {
	t.Helper()
	refs, err := rs.ListRefs(RefNamespace)
	if err != nil {
		t.Fatal(err)
	}
	oid, err := rs.ResolveRef(SnapshotRef)
	if err != nil {
		t.Fatal(err)
	}
	data, err := rs.ReadBlob(oid)
	if err != nil {
		t.Fatal(err)
	}
	fields := strings.Fields(string(data))
	if len(fields) != 2 || fields[1] != snapshotHash(refs) {
		t.Fatalf("snapshot %q does not match current refs %v", data, refs)
	}
	if _, err := time.Parse(time.RFC3339Nano, fields[0]); err != nil {
		t.Fatal(err)
	}
	return oid
}

func TestGitStore_WritesAdvanceSnapshot(t *testing.T) {
	gs, rs, _ := newGitStoreRepo(t)
	task, err := gs.Create(Task{Title: "Task"})
	if err != nil {
		t.Fatal(err)
	}
	created := assertCurrentSnapshot(t, rs)
	if _, err := gs.SoftDelete(task.ID); err != nil {
		t.Fatal(err)
	}
	if deleted := assertCurrentSnapshot(t, rs); deleted == created {
		t.Fatal("soft delete kept the previous snapshot")
	}
	if _, err := gs.HardDelete(task.ID); err != nil {
		t.Fatal(err)
	}
	assertCurrentSnapshot(t, rs)
}

func TestGitTasks_Sync_SkipsMatchingSnapshotAndChecksLegacyWrites(t *testing.T) {
	bare := t.TempDir()
	runGit(t, bare, "init", "--bare", "-b", "main")
	dir := newDetectRepo(t)
	runGit(t, dir, "remote", "add", "origin", bare)
	spy := &pushCountingGit{Git: &ExecGit{Dir: dir}}
	local := NewGitStore(spy)
	tasks := NewGitTasks(local)
	if _, err := tasks.Add(Task{Title: "Local task"}); err != nil {
		t.Fatal(err)
	}
	if _, err := tasks.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	origin := NewRefStore(&ExecGit{Dir: bare})
	original := assertCurrentSnapshot(t, origin)
	report, err := tasks.Sync(t.Context())
	if err != nil || !report.Integrate.Unchanged || spy.pushCalls != 1 {
		t.Fatalf("repeat sync = %+v, %v, push count = %d", report, err, spy.pushCalls)
	}
	// Simulate an older writer that publishes a task without changing state.
	seedTaskAtRef(t, origin, TasksRefPrefix+"2", Task{ID: 2, Title: "Legacy writer"})
	report, err = tasks.Sync(t.Context())
	if err != nil || report.Integrate.Unchanged || len(report.Integrate.Imported) != 1 {
		t.Fatalf("sync after a legacy write = %+v, %v", report, err)
	}
	if repaired := assertCurrentSnapshot(t, origin); repaired == original {
		t.Fatal("origin still has the stale snapshot")
	}
}

func TestGitTasks_Sync_PushCannotRacePastWipe(t *testing.T) {
	bare := t.TempDir()
	runGit(t, bare, "init", "--bare", "-b", "main")
	dir := newDetectRepo(t)
	runGit(t, dir, "remote", "add", "origin", bare)
	local := NewGitStore(&ExecGit{Dir: dir})
	tasks := NewGitTasks(local)
	if _, err := tasks.Add(Task{Title: "Original task"}); err != nil {
		t.Fatal(err)
	}
	if _, err := tasks.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := tasks.Add(Task{Title: "Unpushed task"}); err != nil {
		t.Fatal(err)
	}
	observed, err := local.PullContext(t.Context())
	if err != nil || observed.origin == nil {
		t.Fatalf("pull before wipe = %+v, %v", observed, err)
	}
	origin := NewGitStore(&ExecGit{Dir: bare})
	if _, err := origin.MoveTasksToFile(NewFileStore(filepath.Join(t.TempDir(), "TASKS.md"))); err != nil {
		t.Fatal(err)
	}
	if _, err := local.pushSnapshot(t.Context(), observed.origin); err == nil {
		t.Fatal("a push with the old state lease succeeded after the wipe")
	}
	if refs, err := origin.refs.ListRefs(RefNamespace); err != nil || len(refs) != 0 {
		t.Fatalf("origin after stale push = %v, %v", refs, err)
	}
	assertCurrentSnapshot(t, origin.refs)
}
