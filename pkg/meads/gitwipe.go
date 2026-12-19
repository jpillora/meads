package meads

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"
)

// WipeRef records the most recent empty snapshot. It sits outside RefNamespace
// so it survives a move to file mode without making the repository git-mode.
// The local copy records the last wipe this clone has applied.
const WipeRef = "refs/meads-wipes/latest"

const (
	remoteWipeRef    = "refs/meads-remote-wipes/latest"
	wipeFetchRefspec = "+refs/meads-wipes/*:refs/meads-remote-wipes/*"
)

var emptyRefHash = fmt.Sprintf("%x", sha256.Sum256(nil))

func (g *GitStore) writeWipe() (OID, error) {
	return g.refs.WriteBlob([]byte(time.Now().UTC().Format(time.RFC3339Nano) + " " + emptyRefHash + "\n"))
}

func (g *GitStore) readWipe(oid OID) (time.Time, error) {
	blob, err := g.refs.ReadBlob(oid)
	if err != nil {
		return time.Time{}, err
	}
	fields := strings.Fields(string(blob))
	if len(fields) != 2 || fields[1] != emptyRefHash {
		return time.Time{}, fmt.Errorf("invalid Meads wipe marker %s", oid)
	}
	return time.Parse(time.RFC3339Nano, fields[0])
}

func (g *GitStore) fileModeAfterWipe() (bool, error) {
	oid, err := g.refs.resolveOptionalRef(WipeRef)
	if err != nil || oid == ZeroOID {
		return false, err
	}
	for _, prefix := range []string{RefNamespace, RemoteRefNamespace} {
		refs, err := g.refs.ListRefs(prefix)
		if err != nil || len(refs) != 0 {
			return false, err
		}
	}
	return true, nil
}

func (r *RefStore) resolveOptionalRef(name string) (OID, error) {
	oid, err := r.ResolveRef(name)
	if errors.Is(err, ErrRefNotFound) {
		return ZeroOID, nil
	}
	return oid, err
}

// applyFetchedWipe acknowledges a new origin snapshot in the same transaction
// as clearing the old refs. A repeat fetch can therefore never clear tasks
// created after this clone switched back to git mode.
func (g *GitStore) applyFetchedWipe() (time.Time, error) {
	remote, err := g.refs.resolveOptionalRef(remoteWipeRef)
	if err != nil || remote == ZeroOID {
		return time.Time{}, err
	}
	local, err := g.refs.resolveOptionalRef(WipeRef)
	if err != nil || remote == local {
		return time.Time{}, err
	}
	when, err := g.readWipe(remote)
	if err != nil {
		return time.Time{}, err
	}
	updates := []RefUpdate{{Name: WipeRef, Prev: local, Next: remote}}
	for _, prefix := range []string{RefNamespace, RemoteRefNamespace} {
		refs, err := g.refs.ListRefs(prefix)
		if err != nil {
			return time.Time{}, err
		}
		for name, oid := range refs {
			updates = append(updates, RefUpdate{Name: name, Prev: oid, Next: ZeroOID})
		}
	}
	initCheck, err := g.refs.resolveOptionalRef(InitCheckRef)
	if err != nil {
		return time.Time{}, err
	}
	if initCheck != ZeroOID {
		updates = append(updates, RefUpdate{Name: InitCheckRef, Prev: initCheck, Next: ZeroOID})
	}
	if err := g.refs.AtomicUpdate(updates); err != nil {
		return time.Time{}, err
	}
	return when, nil
}

// acknowledgeFetchedWipe is for Git-mode initialization with an empty local
// task namespace. The new tasks belong to the generation being acknowledged.
func (g *GitStore) acknowledgeFetchedWipe() error {
	remote, err := g.refs.resolveOptionalRef(remoteWipeRef)
	if err != nil || remote == ZeroOID {
		return err
	}
	local, err := g.refs.resolveOptionalRef(WipeRef)
	if err != nil || remote == local {
		return err
	}
	if _, err := g.readWipe(remote); err != nil {
		return err
	}
	return g.refs.CompareAndSwap(WipeRef, remote, local)
}

// PrepareWipeForImport records the remote wipe before a fresh file-to-Git
// import. As with Git initialization, these newly written tasks follow it.
func (g *GitStore) PrepareWipeForImport() error {
	ctx, cancel := context.WithTimeout(context.Background(), remoteProbeTimeout)
	defer cancel()
	if err := runContext(ctx, g.git, "remote", "get-url", "origin"); err != nil {
		return nil
	}
	marker, err := outputContext(ctx, g.git, "ls-remote", "--refs", "origin", WipeRef)
	if err != nil || marker == "" {
		// Imports can work offline. An unobserved wipe will be seen on sync.
		return nil
	}
	return g.fetchAndAcknowledgeWipe(ctx)
}

func (g *GitStore) fetchAndAcknowledgeWipe(ctx context.Context) error {
	if err := runContext(ctx, g.git, "fetch", "--prune", "--no-prune-tags", "--no-tags", "--refmap=", "origin", wipeFetchRefspec); err != nil {
		return err
	}
	return g.acknowledgeFetchedWipe()
}

// mayPushAfterPullFailure checks the marker directly when the fetch failed.
// A read failure or an unapplied wipe must block the fallback push.
func (g *GitStore) mayPushAfterPullFailure(ctx context.Context) error {
	remote, err := outputContext(ctx, g.git, "ls-remote", "--refs", "origin", WipeRef)
	if err != nil {
		return fmt.Errorf("verifying the wipe marker before pushing %s*: %w", RefNamespace, err)
	}
	if remote == "" {
		return nil
	}
	local, err := g.refs.resolveOptionalRef(WipeRef)
	if err != nil {
		return err
	}
	if remote != string(local)+"\t"+WipeRef {
		return fmt.Errorf("origin has a Meads wipe that this clone has not applied")
	}
	return nil
}
