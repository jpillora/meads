package meads

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/go-git/go-billy/v5/util"
)

// LockRefSync serializes a Git-to-file move with CLI sync across worktrees.
func (g *GitStore) LockRefSync() (func() error, error) {
	dir, err := g.git.Output("rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return nil, err
	}
	lock, err := acquireLocal(filepath.Join(dir, LockFileName))
	if err != nil {
		return nil, fmt.Errorf("locking Meads refs for sync or conversion: %w", err)
	}
	return lock.release, nil
}

// ExportTasksFile copies all current local tasks to a new file.
func (g *GitStore) ExportTasksFile(dst *Store) (int, error) {
	tasks, err := g.LoadAll()
	if err != nil {
		return 0, err
	}
	return len(tasks), dst.importVerified(tasks, false)
}

// MoveTasksToFile integrates origin's tasks, verifies the file export, then
// deletes the exported refs on origin and in the local repository. The file
// and local task refs are retained if the remote rejects ref deletion.
func (g *GitStore) MoveTasksToFile(dst *Store) (int, error) {
	unlock, err := g.LockRefSync()
	if err != nil {
		return 0, err
	}
	defer unlock()

	remotes, err := g.git.Output("remote")
	if err != nil {
		return 0, err
	}
	hasOrigin := slices.Contains(strings.Fields(remotes), "origin")
	if hasOrigin {
		if err := g.git.Run("fetch", "--prune", "--no-prune-tags", "--no-tags", "--refmap=", "origin", FetchRefspec, wipeFetchRefspec, snapshotFetchRefspec); err != nil {
			return 0, fmt.Errorf("fetching Meads refs from origin: %w", err)
		}
	}
	remote, err := g.refs.ListRefs(RemoteRefNamespace)
	if err != nil {
		return 0, err
	}
	if len(remote) != 0 {
		if _, err := g.Integrate(); err != nil {
			return 0, fmt.Errorf("integrating fetched tasks: %w", err)
		}
	}
	local, err := g.refs.ListRefs(RefNamespace)
	if err != nil {
		return 0, err
	}
	marker, err := g.refs.ResolveRef(InitCheckRef)
	if err != nil && !errors.Is(err, ErrRefNotFound) {
		return 0, err
	}
	tasksByID, _, err := g.loadTasksAtRefs(TasksRefPrefix, ConfigRef, local)
	if err != nil {
		return 0, err
	}
	tasks := sortedTasks(tasksByID)
	if err := dst.importVerified(tasks, true); err != nil {
		return 0, err
	}
	if err := g.removeExportedRefs(local, remote, marker, hasOrigin); err != nil {
		return 0, fmt.Errorf("task data is saved in %s, but Git ref cleanup failed: %w", dst.Path(), err)
	}
	return len(tasks), nil
}

func (g *GitStore) removeExportedRefs(local, remote map[string]OID, marker OID, hasOrigin bool) error {
	current, err := g.refs.ListRefs(RefNamespace)
	if err != nil {
		return err
	}
	if !maps.Equal(local, current) {
		return fmt.Errorf("local Meads refs changed during conversion")
	}
	wipe, err := g.writeWipe()
	if err != nil {
		return err
	}
	localWipe, err := g.refs.resolveOptionalRef(WipeRef)
	if err != nil {
		return err
	}
	localSnapshot, err := g.refs.resolveOptionalRef(SnapshotRef)
	if err != nil {
		return err
	}
	if hasOrigin {
		if err := g.deleteOriginRefs(remote, wipe); err != nil {
			return err
		}
		if err := g.removeFetchRefspec(); err != nil {
			return err
		}
	}
	// The push can remove remote-tracking refs itself. Check the ones that
	// remain against the fetched snapshot before including them in the batch.
	cached, err := g.refs.ListRefs(RemoteRefNamespace)
	if err != nil {
		return err
	}
	updates := []RefUpdate{
		{Name: WipeRef, Prev: localWipe, Next: wipe},
		{Name: SnapshotRef, Prev: localSnapshot, Next: wipe},
	}
	for name, oid := range local {
		updates = append(updates, RefUpdate{Name: name, Prev: oid, Next: ZeroOID})
	}
	for name, oid := range cached {
		if remote[name] != oid {
			return fmt.Errorf("cached Meads ref %s changed during conversion", name)
		}
		updates = append(updates, RefUpdate{Name: name, Prev: oid, Next: ZeroOID})
	}
	if marker != "" {
		updates = append(updates, RefUpdate{Name: InitCheckRef, Prev: marker, Next: ZeroOID})
	}
	if err := g.refs.AtomicUpdate(updates); err != nil {
		return err
	}
	current, err = g.refs.ListRefs(RefNamespace)
	if err == nil && len(current) != 0 {
		return fmt.Errorf("new local Meads refs appeared during conversion")
	}
	return err
}

func (g *GitStore) deleteOriginRefs(remote map[string]OID, wipe OID) error {
	previous, err := g.refs.resolveOptionalRef(remoteWipeRef)
	if err != nil {
		return err
	}
	state, err := g.refs.resolveOptionalRef(remoteSnapshotRef)
	if err != nil {
		return err
	}
	args := []string{"push", "--atomic", snapshotLease(WipeRef, previous), snapshotLease(SnapshotRef, state)}
	updates := []string{string(wipe) + ":" + WipeRef, string(wipe) + ":" + SnapshotRef}
	for _, cached := range slices.Sorted(maps.Keys(remote)) {
		name := RefNamespace + strings.TrimPrefix(cached, RemoteRefNamespace)
		args = append(args, "--force-with-lease="+name+":"+string(remote[cached]))
		updates = append(updates, ":"+name)
	}
	args = append(append(args, "origin"), updates...)
	if err := g.git.Run(args...); err != nil {
		return fmt.Errorf("publishing the Meads wipe on origin: %w", err)
	}
	remaining, err := g.git.Output("ls-remote", "--refs", "--sort=refname", "origin", RefNamespace+"*", SnapshotRef, WipeRef)
	if err != nil {
		return fmt.Errorf("verifying Meads ref removal on origin: %w", err)
	}
	if remaining != string(wipe)+"\t"+SnapshotRef+"\n"+string(wipe)+"\t"+WipeRef {
		return fmt.Errorf("origin does not match the empty Meads snapshot after conversion")
	}
	return nil
}

func (g *GitStore) removeFetchRefspec() error {
	err := g.git.Run("config", "--local", "--fixed-value", "--unset-all", "remote.origin.fetch", FetchRefspec)
	// git config exits 5 when no value matched the requested unset.
	var exitErr interface{ ExitCode() int }
	if err != nil && !(errors.As(err, &exitErr) && exitErr.ExitCode() == 5) {
		return fmt.Errorf("removing Meads fetch refspec: %w", err)
	}
	return nil
}

func (s *Store) importVerified(tasks []Task, allowExisting bool) error {
	content := s.formatImport(tasks)
	if err := checkTaskRoundTrip(tasks, s.fmt.Parse(content).Tasks); err != nil {
		return fmt.Errorf("%s cannot represent the task data exactly: %w", s.Path(), err)
	}
	if err := s.writeImport(content); err != nil && !(allowExisting && errors.Is(err, os.ErrExist)) {
		return err
	}
	written, err := util.ReadFile(s.fs, s.file)
	if err != nil {
		return err
	}
	if err := checkTaskRoundTrip(tasks, s.fmt.Parse(string(written)).Tasks); err != nil {
		return fmt.Errorf("%s already exists with different task data: %w", s.Path(), err)
	}
	return nil
}

func checkTaskRoundTrip(want, got []Task) error {
	if len(want) != len(got) {
		return fmt.Errorf("expected %d tasks, read back %d", len(want), len(got))
	}
	for i, task := range want {
		a, err := task.MarshalJSON()
		if err != nil {
			return err
		}
		b, err := got[i].MarshalJSON()
		if err != nil {
			return err
		}
		if !bytes.Equal(a, b) {
			return fmt.Errorf("task %d changed during the round trip", task.ID)
		}
	}
	return nil
}
