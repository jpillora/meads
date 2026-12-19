package meads

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// SnapshotRef identifies the latest state of refs/meads/* without making the
// repository appear to be in Git mode after an empty snapshot.
const SnapshotRef = "refs/meads-state/latest"

const (
	remoteSnapshotRef    = "refs/meads-remote-state/latest"
	snapshotFetchRefspec = "+refs/meads-state/*:refs/meads-remote-state/*"
)

func snapshotHash(refs map[string]OID) string {
	var manifest strings.Builder
	for _, name := range slices.Sorted(maps.Keys(refs)) {
		manifest.WriteString(name)
		manifest.WriteByte(' ')
		manifest.WriteString(string(refs[name]))
		manifest.WriteByte('\n')
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(manifest.String())))
}

func (r *RefStore) writeSnapshot(hash string) (OID, error) {
	return r.WriteBlob([]byte(time.Now().UTC().Format(time.RFC3339Nano) + " " + hash + "\n"))
}

func (r *RefStore) snapshotMatches(oid OID, hash string) (bool, error) {
	if oid == "" || oid == ZeroOID {
		return false, nil
	}
	data, err := r.ReadBlob(oid)
	if err != nil {
		return false, err
	}
	fields := strings.Fields(string(data))
	return len(fields) == 2 && fields[1] == hash, nil
}

func needsSnapshot(updates []RefUpdate) bool {
	changed := false
	for _, update := range updates {
		if update.Name == SnapshotRef {
			return false // the caller supplied the snapshot in the transaction
		}
		changed = changed || strings.HasPrefix(update.Name, RefNamespace)
	}
	return changed
}

func (r *RefStore) snapshotUpdate(updates []RefUpdate) (RefUpdate, error) {
	// Read the previous marker before building the manifest. A competing
	// writer that commits while we read changes the CAS precondition.
	prev, err := r.resolveOptionalRef(SnapshotRef)
	if err != nil {
		return RefUpdate{}, err
	}
	refs, err := r.ListRefs(RefNamespace)
	if err != nil {
		return RefUpdate{}, err
	}
	for _, update := range updates {
		if !strings.HasPrefix(update.Name, RefNamespace) {
			continue
		}
		if update.Next == ZeroOID {
			delete(refs, update.Name)
		} else {
			refs[update.Name] = update.Next
		}
	}
	next, err := r.writeSnapshot(snapshotHash(refs))
	return RefUpdate{Name: SnapshotRef, Prev: prev, Next: next}, err
}
