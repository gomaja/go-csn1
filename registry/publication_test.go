package registry

import (
	"slices"
	"testing"

	"github.com/gomaja/go-csn1/runtime"
)

func withCodecs(d runtime.Descriptor) runtime.Descriptor {
	d.Decode = func([]byte) (any, error) { return nil, nil }
	d.DecodeFrom = func(*runtime.Reader) (any, error) { return nil, nil }
	d.DecodeWithCollector = func([]byte, *runtime.Collector) (any, error) { return nil, nil }
	d.Encode = func(any) ([]byte, error) { return nil, nil }
	d.Canonical = d.Encode
	d.CanonicalAtLength = func(any, int) ([]byte, error) { return nil, nil }
	return d
}

func TestPublicationCapabilities(t *testing.T) {
	entries := publishedDescriptors()
	if len(entries) == 0 {
		t.Fatal("empty catalogue")
	}
	if err := newLookupIndex(entries).versionErr; err != nil {
		t.Fatal(err)
	}
	got := slices.Collect(All())
	if len(got) != len(entries) {
		t.Fatal("iterator dropped entries")
	}
	got[0].Name = "changed"
	for d := range All() {
		if d.Name == "changed" {
			t.Fatal("aliased catalogue")
		}
		break
	}
	for _, mutate := range []func(*runtime.Descriptor){
		func(d *runtime.Descriptor) { d.Decode = nil },
		func(d *runtime.Descriptor) { d.CanonicalAtLength = nil },
		func(d *runtime.Descriptor) {
			d.EncodeWithContext = func(any, runtime.SI4ACS) ([]byte, error) { return nil, nil }
		},
		func(d *runtime.Descriptor) { d.SourceOrigin = -1 },
	} {
		d := withCodecs(runtime.Descriptor{Standard: "X", Version: "1", Clause: "1", Name: "test"})
		mutate(&d)
		if newLookupIndex([]runtime.Descriptor{d}).versionErr == nil {
			t.Fatal("invalid descriptor accepted")
		}
	}
}

func TestOriginByContext(t *testing.T) {
	a := withCodecs(runtime.Descriptor{Standard: "X", Version: "1", Clause: "1", Name: "test", SourceOrigin: 7})
	b := a
	b.Context, b.SourceOrigin = "B", 14
	installLookupCatalogue(t, []runtime.Descriptor{a, b})
	if SourceOrigin(a) != 7 || SourceOrigin(b) != 14 {
		t.Fatal("lost qualified source origin")
	}
	installLookupCatalogue(t, []runtime.Descriptor{a, b, b})
	if SourceOrigin(a) != 0 {
		t.Fatal("returned origin from invalid index")
	}
}
