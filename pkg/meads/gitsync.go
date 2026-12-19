package meads

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"slices"
	"strings"
)

type originSnapshot struct {
	refs  map[string]OID
	state OID
	wipe  OID
}

func (g *GitStore) fetchSnapshot(ctx context.Context) (*originSnapshot, map[string]OID, error) {
	args := []string{
		"-c", "remote.origin.fetch=" + wipeFetchRefspec,
		"-c", "remote.origin.fetch=" + snapshotFetchRefspec,
		"-c", "remote.origin.fetch=" + FetchRefspec,
		"fetch", "--atomic",
	}
	out, err := outputContext(ctx, g.git, append(slices.Clone(args), "--porcelain", "--verbose", "origin")...)
	if err != nil {
		// Older Git versions reject --porcelain before reaching the remote.
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 129 {
			return nil, nil, runContext(ctx, g.git, append(args, "origin")...)
		}
		return nil, nil, err
	}
	seen := make(map[string]OID)
	for line := range strings.SplitSeq(out, "\n") {
		fields := strings.Fields(line)
		// Fast-forwards have a space flag. Git also reports up-to-date refs
		// with --verbose, so an absent destination was absent from this fetch.
		if len(fields) < 3 {
			continue
		}
		name, tip := fields[len(fields)-1], OID(fields[len(fields)-2])
		if tip != ZeroOID && (strings.HasPrefix(name, RemoteRefNamespace) || name == remoteSnapshotRef || name == remoteWipeRef) {
			seen[name] = tip
		}
	}
	origin := &originSnapshot{refs: make(map[string]OID), state: seen[remoteSnapshotRef], wipe: seen[remoteWipeRef]}
	for name, tip := range seen {
		if suffix, ok := strings.CutPrefix(name, RemoteRefNamespace); ok {
			origin.refs[RefNamespace+suffix] = tip
		}
	}
	return origin, seen, nil
}

func (g *GitStore) fetchedLocalRefs(seen map[string]OID) (map[string]OID, error) {
	refs, err := g.refs.listRefs(RefNamespace, RemoteRefNamespace, remoteSnapshotRef, remoteWipeRef)
	if err != nil {
		return nil, err
	}
	var stale []RefUpdate
	for name, tip := range refs {
		if strings.HasPrefix(name, RefNamespace) {
			continue
		}
		delete(refs, name)
		if fetched, ok := seen[name]; !ok {
			stale = append(stale, RefUpdate{Name: name, Prev: tip, Next: ZeroOID})
		} else if fetched != tip {
			return nil, fmt.Errorf("fetched ref %s changed during sync: %w", name, ErrCASConflict)
		} else {
			delete(seen, name)
		}
	}
	if len(seen) != 0 {
		return nil, fmt.Errorf("fetched refs disappeared during sync: %w", ErrCASConflict)
	}
	if len(stale) > 0 {
		if err := g.refs.AtomicUpdate(stale); err != nil {
			return nil, err
		}
	}
	return refs, nil
}

func (g *GitStore) readOriginSnapshot(ctx context.Context) (*originSnapshot, error) {
	out, err := outputContext(ctx, g.git, "ls-remote", "--refs", "origin", RefNamespace+"*", SnapshotRef, WipeRef)
	if err != nil {
		return nil, fmt.Errorf("reading origin's %s* snapshot: %w", RefNamespace, err)
	}
	origin := &originSnapshot{refs: make(map[string]OID)}
	for line := range strings.SplitSeq(out, "\n") {
		tip, name, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		switch name {
		case SnapshotRef:
			origin.state = OID(tip)
		case WipeRef:
			origin.wipe = OID(tip)
		default:
			origin.refs[name] = OID(tip)
		}
	}
	return origin, nil
}

func snapshotLease(name string, oid OID) string {
	if oid == ZeroOID {
		oid = ""
	}
	return "--force-with-lease=" + name + ":" + string(oid)
}

func (g *GitStore) pushSnapshot(ctx context.Context, origin *originSnapshot) (string, error) {
	fetched := origin != nil
	if origin == nil {
		var err error
		origin, err = g.readOriginSnapshot(ctx)
		if err != nil {
			return "", err
		}
		if origin.wipe != "" {
			applied, err := g.refs.resolveOptionalRef(WipeRef)
			if err != nil {
				return "", err
			}
			if origin.wipe != applied {
				return "", fmt.Errorf("origin has a Meads wipe that this clone has not applied")
			}
		}
	}
	local, err := g.refs.listRefs(RefNamespace, SnapshotRef)
	if err != nil {
		return "", err
	}
	marker := local[SnapshotRef]
	delete(local, SnapshotRef)
	next := maps.Clone(origin.refs)
	args := []string{"push", "--porcelain", "--atomic", snapshotLease(SnapshotRef, origin.state), "origin"}
	var updates []string
	for _, name := range slices.Sorted(maps.Keys(local)) {
		tip := local[name]
		if next[name] != tip {
			updates = append(updates, string(tip)+":"+name)
			next[name] = tip
		}
	}
	hash := snapshotHash(next)
	if fetched && len(updates) == 0 {
		if matches, err := g.refs.snapshotMatches(origin.state, hash); matches || err != nil {
			return "", err
		}
	}
	matches, err := g.refs.snapshotMatches(marker, hash)
	if err != nil {
		return "", err
	}
	if !matches || marker == origin.state {
		marker, err = g.refs.writeSnapshot(hash)
		if err != nil {
			return "", err
		}
	}
	// Pin the source tips. A concurrent local write can produce the next
	// snapshot, but cannot change the refs included in this push.
	return combinedOutputContext(ctx, g.git, append(append(args, updates...), string(marker)+":"+SnapshotRef)...)
}
