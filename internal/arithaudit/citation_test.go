package arithaudit

import "testing"

func TestReviewAnchor(t *testing.T) {
	const src = "package p\n type state struct { n, limit int }\nfunc step(s state) int {if s.n >= s.limit { return 0 }; return s.n+1 }"
	scan := func(text string) Finding {
		t.Helper()
		fs, err := ScanSource("runtime/sample.go", []byte(text))
		if err != nil || len(fs) != 1 {
			t.Fatal(fs, err)
		}
		return fs[0]
	}
	f := scan(src)
	allowed := map[string]Classification{f.Signature(): {Count: 1, Reason: f.Proof}}
	if CheckAllowlist([]Finding{f}, allowed) == nil {
		t.Fatal("missing invariant")
	}
	allowed[f.Signature()] = Classification{Count: 1, Reason: f.Proof + " | n is strictly below limit"}
	if err := CheckAllowlist([]Finding{scan("\n" + src)}, allowed); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{"if s.limit >= s.n {return 0}", "if s.limit >= 0 {return 0}", "if s.n >= s.limit {return 0}; s.n = s.limit"} {
		got := scan("package p\n type state struct { n, limit int }\nfunc step(s state) int {" + body + ";return s.n+1}")
		if CheckAllowlist([]Finding{got}, allowed) == nil {
			t.Fatal(body)
		}
	}
}
