package arithaudit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDominatingBounds(t *testing.T) {
	const guard = "if n < 0 || n > 131072 { return 0 }; "
	const body = "return n*8"
	const header = "package p\nfunc scale(n int) int { "
	scan := func(src string) []Finding {
		t.Helper()
		f, err := ScanSource("runtime/sample.go", []byte(src+" }"))
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	f := scan(header + guard + body)
	if len(f) != 1 || f[0].Proof != "integer-range" || f[0].Model != "32/64" {
		t.Fatal(f)
	}
	allowed := map[string]Classification{f[0].Signature(): {Count: 1, Reason: f[0].Proof}}
	moved := scan("\n\n" + header + guard + body)
	if err := CheckAllowlist(moved, allowed); err != nil || moved[0].Line != f[0].Line+2 {
		t.Fatal(moved, err)
	}
	for _, src := range []string{
		body, strings.Replace(guard, ">", "<", 1) + body,
		strings.Replace(guard, "return 0", "_ = n", 1) + body,
		guard + "n = 1<<30; " + body, "v:=n*8; " + guard + "return v",
		guard + "p:=&n; *p=1<<30; " + body,
		guard + "{n:=1<<30; " + body + "}",
		guard + "func(){n=1<<30}(); " + body,
	} {
		got := scan(header + src)
		if len(got) != 1 || CheckAllowlist(got, allowed) == nil {
			t.Errorf("accepted %q: %+v", src, got)
		}
	}
}

func TestTypedSiblingHelper(t *testing.T) {
	dir := t.TempDir()
	write := func(name, src string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name+".go"), []byte("package sample\n"+src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("helper", "type Width int16\nfunc helper(v int) Width { return Width(-v) }")
	write("use", "func convert(v int) Width { return helper(v) }")
	f, err := ScanTree(dir, []string{"."})
	if err != nil || len(f) != 2 {
		t.Fatal(f, err)
	}
	kinds := map[string]bool{}
	for _, v := range f {
		kinds[v.Kind] = true
		if v.Declaration != "helper" || v.Model != "32/64" || !strings.Contains(v.Proof, "review:") {
			t.Error(v)
		}
	}
	if !kinds["conversion"] || !kinds["unary"] {
		t.Fatal(f)
	}
	for _, bad := range []string{"var x = missing", "var x = int(1<<32)"} {
		write("use", bad)
		if _, err := ScanTree(dir, []string{"."}); err == nil {
			t.Fatal("missing type error", bad)
		}
	}
}
