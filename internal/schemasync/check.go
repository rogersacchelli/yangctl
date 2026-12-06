package schemasync

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/rogersacchelli/yangctl/internal/nc"
	"github.com/rogersacchelli/yangctl/internal/store"
	"github.com/rogersacchelli/yangctl/internal/yanglib"
)

// OutOfSyncError says the device's modules differ from the last sync.
type OutOfSyncError struct{ Reason string }

func (e *OutOfSyncError) Error() string {
	return "the device's modules changed since the last schema sync (" + e.Reason + ")"
}

// Check compares the device's module set with the manifest of the last
// sync. It asks only for the yang-library content-id when both have one,
// else reads the module list. It returns an *OutOfSyncError when they
// differ.
func Check(ctx context.Context, g yanglib.Getter, man *store.Manifest) error {
	if man == nil || man.Library == nil {
		return &OutOfSyncError{Reason: "never synced"}
	}
	if man.Library.ContentID != "" {
		id, err := yanglib.FetchContentID(ctx, g)
		if errors.Is(err, nc.ErrSessionLost) {
			return err
		}
		if err == nil && id != "" {
			if id == man.Library.ContentID {
				return nil
			}
			return &OutOfSyncError{Reason: fmt.Sprintf("yang-library content-id %s, synced %s", id, man.Library.ContentID)}
		}
	}
	lib, _, err := yanglib.Fetch(ctx, g)
	if err != nil {
		return fmt.Errorf("reading the device's modules: %w", err)
	}
	if reason := diffLibraries(man.Library, lib); reason != "" {
		return &OutOfSyncError{Reason: reason}
	}
	return nil
}

// diffLibraries describes how the device's library differs from the synced
// one, or returns "". Modules the sync fetched only for imports
// (Discovered) and store keys are ignored.
func diffLibraries(synced, device *yanglib.Library) string {
	a, b := moduleSet(synced), moduleSet(device)
	var changes []string
	names := map[string]bool{}
	for n := range a {
		names[n] = true
	}
	for n := range b {
		names[n] = true
	}
	sorted := make([]string, 0, len(names))
	for n := range names {
		sorted = append(sorted, n)
	}
	sort.Strings(sorted)
	for _, n := range sorted {
		old, inA := a[n]
		cur, inB := b[n]
		switch {
		case !inA:
			changes = append(changes, n+" added")
		case !inB:
			changes = append(changes, n+" removed")
		case old.rev != cur.rev:
			changes = append(changes, fmt.Sprintf("%s %s → %s", n, revOrNone(old.rev), revOrNone(cur.rev)))
		case old.detail != cur.detail:
			changes = append(changes, n+" changed")
		}
	}
	if len(changes) == 0 {
		return ""
	}
	const show = 3
	if len(changes) > show {
		return fmt.Sprintf("%d modules differ: %s, …", len(changes), strings.Join(changes[:show], ", "))
	}
	return strings.Join(changes, ", ")
}

type modState struct{ rev, detail string }

func moduleSet(lib *yanglib.Library) map[string]modState {
	out := map[string]modState{}
	for _, m := range lib.Modules {
		if m.Discovered {
			continue
		}
		feats, devs := slices.Clone(m.Features), slices.Clone(m.Deviations)
		sort.Strings(feats)
		sort.Strings(devs)
		var subs []string
		for _, s := range m.Submodules {
			subs = append(subs, s.Name+"@"+s.Revision)
		}
		sort.Strings(subs)
		out[m.Name] = modState{rev: m.Revision, detail: fmt.Sprintf("impl=%t feat=%s dev=%s sub=%s",
			m.Implemented, strings.Join(feats, ","), strings.Join(devs, ","), strings.Join(subs, ","))}
	}
	return out
}

func revOrNone(r string) string {
	if r == "" {
		return "(no revision)"
	}
	return r
}
