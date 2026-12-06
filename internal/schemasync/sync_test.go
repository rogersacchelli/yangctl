package schemasync

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/rogersacchelli/yangctl/internal/nc"
	"github.com/rogersacchelli/yangctl/internal/schema"
	"github.com/rogersacchelli/yangctl/internal/store"
	"github.com/rogersacchelli/yangctl/internal/yanglib"
)

type fakeDevice struct {
	mu    sync.Mutex
	files map[string]string // name -> text
	calls int
}

func (f *fakeDevice) GetSchema(_ context.Context, id, _ string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	t, ok := f.files[id]
	if !ok {
		return "", fmt.Errorf("no such schema %s", id)
	}
	return t, nil
}

const (
	modA = `module a { namespace "urn:a"; prefix a; import b { prefix b; } include a-sub;
  revision 2024-01-01; container top { leaf x { type b:t; } } }`
	subA = `submodule a-sub { belongs-to a { prefix a; } container sub-top { leaf y { type string; } } }`
	modB = `module b { namespace "urn:b"; prefix b; revision 2023-01-01; typedef t { type string; } }`
)

func lib() *yanglib.Library {
	return &yanglib.Library{Source: "yang-library", Modules: []yanglib.Module{
		{Name: "a", Revision: "2024-01-01", Namespace: "urn:a", Implemented: true,
			Submodules: []yanglib.Submodule{{Name: "a-sub"}}},
	}}
}

func TestRun(t *testing.T) {
	st, err := store.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dev := &fakeDevice{files: map[string]string{"a": modA, "a-sub": subA, "b": modB}}
	ctx := context.Background()

	res, err := Run(ctx, st, lib(), Options{Profile: "dev", Fetcher: dev})
	if err != nil {
		t.Fatal(err)
	}
	// b is not listed by the device: it must be discovered through the import.
	if res.Downloaded != 3 || len(res.Discovered) != 1 || res.Discovered[0] != "b" || len(res.Missing) != 0 {
		t.Fatalf("first run: %+v", res)
	}
	if !res.IndexRebuilt || res.Roots != 2 {
		t.Fatalf("index: %+v", res)
	}

	// Second run: nothing downloaded (revisionless a-sub and b reuse their
	// sha keys from the manifest), index untouched.
	dev.calls = 0
	res, err = Run(ctx, st, lib(), Options{Profile: "dev", Fetcher: dev})
	if err != nil {
		t.Fatal(err)
	}
	if dev.calls != 0 || res.IndexRebuilt || res.Cached != 3 {
		t.Fatalf("second run: calls=%d %+v", dev.calls, res)
	}

	// --force re-downloads and rebuilds.
	res, err = Run(ctx, st, lib(), Options{Profile: "dev", Fetcher: dev, Force: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Downloaded != 3 || !res.IndexRebuilt {
		t.Fatalf("force: %+v", res)
	}
	ix, err := schema.Load(st, "dev")
	if err != nil || ix == nil || ix.Count() != 4 {
		t.Fatalf("load index: %v %+v", err, ix)
	}
}

func TestRunModelsDirFallback(t *testing.T) {
	st, _ := store.New(t.TempDir())
	dir := t.TempDir()
	for name, text := range map[string]string{"a@2024-01-01.yang": modA, "a-sub.yang": subA, "b.yang": modB} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Device knows only a; the rest comes from --models.
	dev := &fakeDevice{files: map[string]string{"a": modA}}
	res, err := Run(context.Background(), st, lib(), Options{Profile: "dev", Fetcher: dev, ModelsDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if res.Downloaded != 1 || res.FromModels != 2 || len(res.Missing) != 0 {
		t.Fatalf("%+v", res)
	}
}

func TestRunRejectsWrongModule(t *testing.T) {
	st, _ := store.New(t.TempDir())
	dev := &fakeDevice{files: map[string]string{"a": modB, "a-sub": subA, "b": modB}}
	res, err := Run(context.Background(), st, lib(), Options{Profile: "dev", Fetcher: dev})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Missing) != 1 || res.Missing[0] != "a@2024-01-01" {
		t.Fatalf("expected a to be missing: %+v", res)
	}
}

func TestRunRejectsTraversal(t *testing.T) {
	st, _ := store.New(t.TempDir())
	l := &yanglib.Library{Modules: []yanglib.Module{{Name: "../../etc/passwd", Implemented: true}}}
	res, err := Run(context.Background(), st, l, Options{Profile: "dev", Fetcher: &fakeDevice{}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Missing) != 1 {
		t.Fatalf("%+v", res)
	}
}

// lostDevice serves the first module, then reports a lost session.
type lostDevice struct {
	fakeDevice
	after int
}

func (f *lostDevice) GetSchema(ctx context.Context, id, rev string) (string, error) {
	f.mu.Lock()
	n := f.calls
	f.mu.Unlock()
	if n >= f.after {
		f.mu.Lock()
		f.calls++
		f.mu.Unlock()
		return "", fmt.Errorf("closed connection: %w", nc.ErrSessionLost)
	}
	return f.fakeDevice.GetSchema(ctx, id, rev)
}

func TestRunStopsOnLostSession(t *testing.T) {
	st, _ := store.New(t.TempDir())
	l := lib()
	l.Modules = append(l.Modules,
		yanglib.Module{Name: "c", Revision: "2024-01-01", Implemented: true},
		yanglib.Module{Name: "d", Revision: "2024-01-01", Implemented: true})
	dev := &lostDevice{fakeDevice: fakeDevice{files: map[string]string{"a": modA}}, after: 1}

	_, err := Run(context.Background(), st, l, Options{Profile: "dev", Fetcher: dev})
	if err == nil || !errors.Is(err, nc.ErrSessionLost) || !strings.Contains(err.Error(), "run schema sync again") || !strings.Contains(err.Error(), "at module 2 of 4") {
		t.Fatalf("got %v", err)
	}
	// One success, one failure, then no more RPCs on the dead session.
	if dev.calls != 2 {
		t.Errorf("get-schema calls = %d, want 2", dev.calls)
	}
	if st.HasModule("a@2024-01-01") == false {
		t.Error("the module fetched before the loss should stay in the store")
	}
	if man, _ := st.LoadManifest("dev"); man != nil {
		t.Error("a manifest was saved for an incomplete sync")
	}
}
