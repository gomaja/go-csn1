// Package registry resolves published CSN.1 definition names and clauses.
// Each module carries one version per standard; version is descriptor metadata,
// not part of a lookup key. Consumers update with main rather than select a
// historical version through this registry.
package registry

import (
	"fmt"
	"iter"
	"sort"
	"sync"

	"github.com/gomaja/go-csn1/runtime"
)

func validateVersions(entries []runtime.Descriptor) error {
	versions := make(map[string]string)
	for _, entry := range entries {
		if entry.Standard == "" || entry.Version == "" {
			return fmt.Errorf("CSN.1 descriptor lacks standard or version")
		}
		if prior, ok := versions[entry.Standard]; ok && prior != entry.Version {
			return fmt.Errorf("multiple versions of %s: %s and %s", entry.Standard, prior, entry.Version)
		}
		versions[entry.Standard] = entry.Version
	}
	return nil
}

// Lookup accepts the definition name exactly as printed. A name with multiple
// clause-qualified definitions is rejected with the candidate clauses.
func Lookup(standard, name string) (runtime.Descriptor, error) {
	return catalogueLookup().lookup(standard, name)
}

// LookupClause resolves the exact specification, clause and printed name.
// It rejects names with more than one publication context.
func LookupClause(standard, clause, name string) (runtime.Descriptor, error) {
	return catalogueLookup().lookupClause(standard, clause, name)
}

// LookupContext resolves the exact specification, clause, printed name and opaque
// publication context. The empty context selects an unqualified definition.
func LookupContext(standard, clause, name, context string) (runtime.Descriptor, error) {
	return catalogueLookup().lookupContext(standard, clause, name, context)
}

// Decode resolves a printed definition name. SI7/SI8 return a typed
// context-required error because TS 44.018 V19.0.0 §10.5.2.35 selects
// their layout from the ACS bit in the containing SI4 message.
func Decode(standard, name string, data []byte) (any, error) {
	d, err := Lookup(standard, name)
	if err != nil {
		return nil, err
	}
	return d.Decode(data)
}

// DecodeWithContext supplies the containing SI4 ACS bit for SI7/SI8.
func DecodeWithContext(standard, name string, data []byte, acs runtime.SI4ACS) (any, error) {
	d, err := Lookup(standard, name)
	if err != nil {
		return nil, err
	}
	if d.DecodeWithContext == nil {
		return nil, &runtime.OperationError{Operation: "context", Kind: runtime.InvalidValue, Location: runtime.Location{Path: d.Name, BitOffset: -1, Source: d.Extent.Source}, Cause: runtime.ErrUnsupported}
	}
	return d.DecodeWithContext(data, acs)
}

// Descriptors returns a detached catalogue in stable standard, clause, name and context
// order. Changing entries or function slots never changes subsequent lookups.
func Descriptors() []runtime.Descriptor { return append([]runtime.Descriptor(nil), catalogue()...) }

var catalogue = sync.OnceValue(func() []runtime.Descriptor {
	entries := publishedDescriptors()
	sortDescriptors(entries)
	return entries
})

func sortDescriptors(entries []runtime.Descriptor) {
	sort.Slice(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.Standard != b.Standard {
			return a.Standard < b.Standard
		}
		if a.Clause != b.Clause {
			return a.Clause < b.Clause
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.Context < b.Context
	})
}

func lookupFailure(standard, clause, name string, cause error) error {
	return &runtime.OperationError{Operation: "lookup", Kind: runtime.InvalidSchema, Location: runtime.Location{Path: name, BitOffset: -1, Source: runtime.Source{Standard: standard, Clause: clause}}, Cause: cause}
}

// SourceOrigin returns the recorded source block coordinate, or zero when no origin contract is recorded.
// TS 44.060 V19.0.0 sections 10.3.1, 10.3.2 and 11.2.0.1-11.2.0.2.
// Descriptor DecodeBits and DecodeBitsWithReport position content there.
// DecodeFrom accepts a caller-owned bounded reader at the same octet phase;
// descriptor byte functions supply the recorded coordinate.
func SourceOrigin(d runtime.Descriptor) int {
	index := catalogueLookup()
	if index.versionErr != nil {
		return 0
	}
	position, ok := index.contexts[contextKey{d.Standard, d.Clause, d.Name, d.Context}]
	if !ok || index.entries[position].Version != d.Version {
		return 0
	}
	return index.entries[position].SourceOrigin
}

// All yields descriptor values in catalogue order. Changing a yielded value
// cannot alter the catalogue or a later lookup.
func All() iter.Seq[runtime.Descriptor] {
	return func(yield func(runtime.Descriptor) bool) {
		for _, d := range catalogue() {
			if !yield(d) {
				return
			}
		}
	}
}

func validateCapabilities(d runtime.Descriptor) error {
	if d.Name == "" || d.Clause == "" || d.SourceOrigin < 0 || d.SourceOrigin > 1<<20 || d.MaxOctets < 0 || d.MaxOctets > 1<<17 || d.Extent.MinimumBits < 0 || d.Extent.Finite && d.Extent.MaximumBits < d.Extent.MinimumBits || d.Extent.Fixed && (!d.Extent.Finite || d.Extent.MinimumBits != d.Extent.MaximumBits) {
		return fmt.Errorf("invalid CSN.1 descriptor identity or extent for %q", d.Name)
	}
	if d.Decode == nil || d.DecodeFrom == nil || d.DecodeWithCollector == nil || d.Encode == nil || d.Canonical == nil || d.CanonicalAtLength == nil {
		return fmt.Errorf("missing required codec callback for %q", d.Name)
	}
	contextual := d.DecodeWithContext != nil
	if contextual != (d.DecodeFromWithContext != nil) || contextual != (d.DecodeWithCollectorWithContext != nil) || contextual != (d.EncodeWithContext != nil) || contextual != (d.CanonicalWithContext != nil) || contextual != (d.CanonicalAtLengthWithContext != nil) {
		return fmt.Errorf("incomplete context callbacks for %q", d.Name)
	}
	return nil
}
