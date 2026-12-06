package schemasync

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/rogersacchelli/yangctl/internal/store"
	"github.com/rogersacchelli/yangctl/internal/yanglib"
)

// libDevice answers yang-library queries; a filter selecting only the
// content-id gets just that.
type libDevice struct {
	contentID string
	modules   string // <module> elements of the module set
	gets      []string
}

func (d *libDevice) Capabilities() []string { return nil }

func (d *libDevice) Get(_ context.Context, filter string) ([]byte, error) {
	d.gets = append(d.gets, filter)
	if !strings.Contains(filter, "yang-library") {
		return nil, errors.New("unknown-element")
	}
	cid := ""
	if d.contentID != "" {
		cid = "<content-id>" + d.contentID + "</content-id>"
	}
	if strings.Contains(filter, "<content-id/>") {
		return []byte(`<yang-library xmlns="urn:ietf:params:xml:ns:yang:ietf-yang-library">` + cid + `</yang-library>`), nil
	}
	return []byte(`<yang-library xmlns="urn:ietf:params:xml:ns:yang:ietf-yang-library">` + cid +
		`<module-set><name>all</name>` + d.modules + `</module-set></yang-library>`), nil
}

const libAB = `<module><name>a</name><revision>2020-01-01</revision><namespace>urn:a</namespace></module>
<module><name>b</name><revision>2021-01-01</revision><namespace>urn:b</namespace><feature>x</feature></module>`

func synced(t *testing.T, d *libDevice) *store.Manifest {
	t.Helper()
	lib, _, err := yanglib.Fetch(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	// What a sync adds: store keys and modules fetched for imports.
	for i := range lib.Modules {
		lib.Modules[i].Key = lib.Modules[i].Name + "@" + lib.Modules[i].Revision
	}
	lib.Modules = append(lib.Modules, yanglib.Module{Name: "dep", Discovered: true})
	d.gets = nil
	return &store.Manifest{Library: lib}
}

func TestCheckContentID(t *testing.T) {
	d := &libDevice{contentID: "41", modules: libAB}
	man := synced(t, d)
	if err := Check(context.Background(), d, man); err != nil {
		t.Fatal(err)
	}
	if len(d.gets) != 1 || !strings.Contains(d.gets[0], "<content-id/>") {
		t.Errorf("with a content-id only it should be read: %q", d.gets)
	}
	d.contentID = "42"
	var oos *OutOfSyncError
	if err := Check(context.Background(), d, man); !errors.As(err, &oos) || !strings.Contains(err.Error(), "content-id 42, synced 41") {
		t.Errorf("changed content-id: %v", err)
	}
}

func TestCheckModuleList(t *testing.T) {
	d := &libDevice{modules: libAB}
	man := synced(t, d)
	if err := Check(context.Background(), d, man); err != nil {
		t.Fatalf("same modules: %v", err)
	}
	var oos *OutOfSyncError
	for _, tc := range []struct{ modules, want string }{
		{strings.Replace(libAB, "2021-01-01", "2022-01-01", 1), "b 2021-01-01 → 2022-01-01"},
		{strings.Replace(libAB, "<feature>x</feature>", "", 1), "b changed"},
		{libAB + `<module><name>c</name><namespace>urn:c</namespace></module>`, "c added"},
		{libAB[:strings.Index(libAB, "\n")], "b removed"},
	} {
		d.modules = tc.modules
		err := Check(context.Background(), d, man)
		if !errors.As(err, &oos) || oos.Reason != tc.want {
			t.Errorf("%s: got %v", tc.want, err)
		}
	}
	if err := Check(context.Background(), d, nil); !errors.As(err, &oos) {
		t.Errorf("never synced: %v", err)
	}
}
