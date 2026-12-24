package runtime

import (
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
)

func TestConcurrentSiblingForks(t *testing.T) {
	const work = 257
	root, err := NewReaderWithOptions(make([]byte, 64), 512, DecodeOptions{
		Collector: NewReceiverCollector(), Limits: Limits{MaxWork: work},
		Diagnostics: DiagnosticOptions{MaxWork: 71},
	})
	if err != nil {
		t.Fatal(err)
	}
	siblings := []*Reader{root.Fork(), root.Fork()}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, r := range siblings {
		wg.Go(func() {
			<-start
			for range work {
				if err := r.Enter("trial"); err != nil {
					var de *DecodeError
					if !errors.As(err, &de) || de.Kind != Limit {
						t.Errorf("enter: %v", err)
					}
					break
				}
				offset := r.Position()
				if _, err := r.ReadUint(1); err != nil {
					t.Error(err)
					return
				}
				r.Set("index", uint64(i))
				if err := r.Observe(offset, 1, 0, Source{}); err != nil {
					t.Error(err)
				}
				if _, err := r.ReadErrorRegion(testSite(Ignore, Source{}), 0); err != nil {
					t.Error(err)
				}
				r.Leave()
			}
		})
	}
	close(start)
	wg.Wait()
	a, b := siblings[0], siblings[1]
	if got := a.Position() + b.Position(); got != work || root.Position() != 0 || root.Enter("extra") == nil {
		t.Fatalf("siblings consumed %d bits, want exactly %d shared entries", got, work)
	}
	if a.collector.count+b.collector.count != 71 || a.collector.receiver.current.regions+b.collector.receiver.current.regions != 71 {
		t.Fatal("diagnostics exceeded or lost shared visits")
	}
}

func TestCommitIsolatesChildMutations(t *testing.T) {
	for _, tc := range []struct {
		name      string
		collector *Collector
	}{
		{"plain", nil}, {"collected", NewReceiverCollector()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent := NewReaderWithCollector([]byte{0xff}, tc.collector)
			child := parent.Fork()
			child.Set("n", 3)
			slot := child.BeginTruncation("record")
			child.RecordTruncation("record", slot, 2)
			child.RecordSpareCount("record", 1)
			if err := child.Enter("original"); err != nil {
				t.Fatal(err)
			}
			child.EnterObservationPath("scope")
			if _, err := child.ReadSpare(); err != nil {
				t.Fatal(err)
			}
			if err := child.Observe(0, 1, 1, Source{}); err != nil {
				t.Fatal(err)
			}
			child.SetZeroExtension(true)
			if _, err := child.ReadUintWithFill(8, Source{}); err != nil {
				t.Fatal(err)
			}
			want := child.Wire()
			parent.Commit(child)
			child.Set("n", 7)
			child.RecordTruncation("record", slot, 4)
			child.RecordSpareCount("record", 9)
			child.LeaveObservationPath()
			child.Leave()
			if err := child.Enter("replaced"); err != nil {
				t.Fatal(err)
			}
			if _, err := child.ReadUintWithFill(2, Source{}); err != nil {
				t.Fatal(err)
			}
			if err := child.Observe(0, 1, 0, Source{}); err != nil {
				t.Fatal(err)
			}
			if n, err := parent.Eval("n"); err != nil || n != 3 {
				t.Errorf("binding after commit = %d, %v", n, err)
			}
			if got := parent.Wire(); !reflect.DeepEqual(got, want) {
				t.Errorf("committed wire changed: %+v, want %+v", got, want)
			}
			if got := parent.ErrorPath("field"); got != "original/field" {
				t.Errorf("committed path changed: %q", got)
			}
			if c := tc.collector; c != nil {
				if err := parent.Observe(0, 1, 1, Source{}); err != nil {
					t.Fatal(err)
				}
				if obs := c.TakeReport().Observations; len(obs) != 2 || obs[1].Location.Path != "original/scope" {
					t.Errorf("observations changed: %+v", obs)
				}
				if fills := c.TakeReceiverReport().ZeroFill; len(fills) != 1 || fills[0].Width != 1 {
					t.Errorf("receiver report changed: %+v", fills)
				}
			}
		})
	}
}

func TestIgnoredFallbackSharesLimits(t *testing.T) {
	for _, limits := range []Limits{{MaxWork: 1}, {MaxDepth: 1}} {
		w, err := NewWriterWithOptions(EncodeOptions{Limits: limits})
		if err != nil {
			t.Fatal(err)
		}
		if err := w.Enter("parent"); err != nil {
			t.Fatal(err)
		}
		err = w.CheckIgnoredFallback(w.MarkFallback(), false, func(r *Reader) error { return r.Enter("known") })
		var op *OperationError
		if !errors.As(err, &op) || op.Kind != Limit {
			t.Errorf("%+v: got %v, want limit error", limits, err)
		}
	}
	w, err := NewWriterWithOptions(EncodeOptions{Limits: Limits{MaxWork: 1}})
	if err != nil {
		t.Fatal(err)
	}
	err = w.CheckIgnoredFallback(w.MarkFallback(), false, func(r *Reader) error {
		if err := r.Enter("candidate"); err != nil {
			return err
		}
		return r.Error(InvalidBranch, "mismatch")
	})
	if err != nil || w.Enter("extra") == nil {
		t.Fatalf("rejected trial must consume one entry: %v", err)
	}
}

func TestChoiceLimitSurvivesRollback(t *testing.T) {
	root, err := NewReaderWithOptions(nil, 0, DecodeOptions{Limits: Limits{MaxWork: 1}})
	if err != nil {
		t.Fatal(err)
	}
	var failures ChoiceErrors
	defer failures.Release()
	first := failures.ForkScoped(root)
	if err := first.Enter("first"); err != nil {
		t.Fatal(err)
	}
	short := first.ErrorAt(Truncated, 4, "short")
	first.Leave()
	failures.Track(short)
	first.Discard()
	second := failures.ForkScoped(root)
	limit := second.Enter("second")
	failures.Track(limit)
	if limit == nil || PreferTruncation(short, limit) != limit || PreferTruncation(limit, short) != limit || PreferTruncation(nil, limit) != limit {
		t.Fatal("limit lost during alternative selection")
	}
}

func TestCommittedTrialWireIsIndependent(t *testing.T) {
	root := NewReader([]byte{0xff})
	var trials ChoiceErrors
	defer trials.Release()
	child := trials.ForkScoped(root)
	slot := child.BeginTruncation("record")
	root.Commit(child)
	child.RecordTruncation("record", slot, 7)
	if root.Wire().TruncatedAt["record"][0] != -1 {
		t.Fatal("committed trial changed parent wire")
	}
}

func TestScopedTrialExtendsInferredRunWithoutCopying(t *testing.T) {
	if raceEnabled {
		t.Skip("pool entries can be dropped under race instrumentation")
	}
	r := NewReader(nil)
	r.SetZeroExtension(true)
	if err := r.ExpectZeros(3); err != nil {
		t.Fatal(err)
	}
	snapshot := r.Fork()
	n := testing.AllocsPerRun(100, func() {
		var choices ChoiceErrors
		arm := choices.ForkScoped(r)
		if err := arm.ExpectZeros(2); err != nil {
			t.Fatal(err)
		}
		r.Commit(arm)
		choices.Release()
	})
	if n != 0 {
		t.Errorf("extending one inferred run allocated %g times per trial", n)
	}
	if got := snapshot.Wire().ImplicitSpans; len(got) != 1 || got[0].Count != 3 {
		t.Fatalf("fork changed: %+v", got)
	}
	if got := r.Wire().ImplicitSpans; len(got) != 1 || got[0].Count != r.VirtualBits() {
		t.Fatalf("committed span: %+v", got)
	}
}

func TestIsLimitError(t *testing.T) {
	root, err := NewReaderWithOptions(nil, 0, DecodeOptions{Limits: Limits{MaxDepth: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if err := root.Enter("outer"); err != nil {
		t.Fatal(err)
	}
	var choices ChoiceErrors
	defer choices.Release()
	arm := choices.ForkScoped(root)
	limit := arm.Enter("inner")
	choices.Track(limit)
	if !IsLimitError(limit) || IsReservedAlternative(limit) {
		t.Fatal("scoped depth limit misclassified")
	}
	kept := choices.Keep(root, limit)
	if !IsLimitError(fmt.Errorf("alternative: %w", kept)) || !IsLimitError(&OperationError{Kind: Limit}) {
		t.Fatal("lost limit after error wrapping")
	}
	for _, err := range []error{nil, errors.New("limit"), root.Error(Truncated, "short"), root.Error(ReservedAlternative, "reserved"), &BoundError{Kind: LengthBound}} {
		if IsLimitError(err) {
			t.Errorf("misclassified %v", err)
		}
	}
}

func TestFallbackWorkCannotBeReused(t *testing.T) {
	w, err := NewWriterWithOptions(EncodeOptions{Limits: Limits{MaxWork: 2}})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Enter("parent"); err != nil {
		t.Fatal(err)
	}
	err = w.CheckIgnoredFallback(w.MarkFallback(), false, func(r *Reader) error {
		if err := r.Fork().Enter("nested"); err != nil {
			t.Fatal(err)
		}
		return w.Enter("extra")
	})
	var op *OperationError
	if !IsLimitError(err) || !errors.As(err, &op) || op.Location.Path != "parent" {
		t.Fatalf("check received a separate budget: %v", err)
	}
}

func TestCommitKeepsCallerCollector(t *testing.T) {
	c := NewReceiverCollector()
	r, trial := NewReader([]byte{0xff}), NewReaderWithCollector([]byte{0xff}, c)
	note := func(r *Reader, name string) {
		at := r.Position()
		_, _ = r.ReadUint(1)
		_ = r.Observe(at, 1, 1, Source{}, name)
	}
	note(trial, "first")
	r.Commit(trial)
	note(r, "second")
	note(trial, "abandoned")
	if got := c.TakeReport().Observations; len(got) != 2 || got[1].Location.Path != "second" {
		t.Fatalf("observations: %+v", got)
	}
}

func TestFallbackFailurePath(t *testing.T) {
	w := NewWriter()
	_ = w.Enter("message")
	err := w.CheckIgnoredFallback(w.MarkFallback(), false, func(r *Reader) error {
		_ = r.Enter("field")
		return r.Error(ReservedAlternative, "reserved")
	})
	var op *OperationError
	if !errors.As(err, &op) || op.Location.Path != "field" {
		t.Fatalf("path changed: %v", err)
	}
}

func TestForkAndCommitDetachRecords(t *testing.T) {
	root := NewReader([]byte{0xf0, 0xff})
	child := root.Fork()
	for range 3 { // leaves room for a fourth record in the backing array
		_, _ = child.ReadSpare()
	}
	child.BeginTruncation("list")
	a, b := child.Fork(), child.Fork()
	root.Commit(child)
	a.RecordTruncation("list", 0, 1)
	b.RecordTruncation("list", 0, 2)
	for i, r := range []*Reader{a, b, root, child} {
		_, _ = r.ReadUint(i % 2) // the fourth spare is 1 for even i, 0 for odd i
		_, _ = r.ReadSpare()
	}
	for i, r := range []*Reader{a, b, root, child} {
		spare, count := []byte{0x80, 0, 0x80, 0}[i], []int{1, 2, -1, -1}[i]
		if w := r.Wire(); w.Spare[3].Bytes[0] != spare || w.TruncatedAt["list"][0] != count {
			t.Errorf("reader %d shares records: %+v", i, w)
		}
	}
}

func TestPackedFieldsStopAtMaxBits(t *testing.T) {
	w, err := NewWriterWithOptions(EncodeOptions{Limits: Limits{MaxBits: 8}})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.WriteUint(0, 9); !IsLimitError(err) || w.Position() != 8 {
		t.Errorf("write stopped at %d: %v", w.Position(), err)
	}
	for _, read := range []func(*Reader) error{
		func(r *Reader) error { _, err := r.ReadUint(12); return err },
		func(r *Reader) error { _, err := r.ReadBitString(12); return err },
	} {
		r, err := NewReaderWithOptions(make([]byte, 2), 16, DecodeOptions{Limits: Limits{MaxBits: 16}})
		if err != nil {
			t.Fatal(err)
		}
		r.SetZeroExtension(true)
		_ = r.PushLimit(4)
		_, _ = r.ReadUint(6) // four received bits, two inferred
		_ = r.PopLimit()
		if err := read(r); !IsLimitError(err) || r.Position() != 14 {
			t.Errorf("read stopped at %d: %v", r.Position(), err)
		}
	}
}
