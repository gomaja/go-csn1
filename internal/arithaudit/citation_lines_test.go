package arithaudit

import (
	"go/ast"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func compilerCheckout(t *testing.T) string {
	t.Helper()
	if root := os.Getenv("GO_CSN1_COMPILER_ROOT"); root != "" {
		return root
	}
	dir, err := exec.Command("git", "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
	if err != nil {
		t.Fatalf("set GO_CSN1_COMPILER_ROOT to the compiler checkout: %v", err)
	}
	return filepath.Join(filepath.Dir(filepath.Dir(strings.TrimSpace(string(dir)))), "protocol-compilers", "csn1")
}

// Resolve by declaration, ignoring line movement. The multiplicity matters:
// another occurrence cannot silently replace a previously unique anchor.
func TestStructuralCitations(t *testing.T) {
	s := auditSnapshot(t)
	allowed, err := ReadAllowlist("../../arithmetic-allowlist.tsv")
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, c := range allowed {
		texts = append(texts, c.Reason)
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		texts = append(texts, string(src))
	}
	compiler := compilerCheckout(t)
	cache := map[string]citationFile{}
	checked := map[string]bool{}
	for _, text := range texts {
		for _, m := range structuralCitation.FindAllStringSubmatch(text, -1) {
			if checked[m[0]] {
				continue
			}
			checked[m[0]] = true
			name := m[1]
			file, ok := s.files[name]
			if !ok {
				file, ok = cache[name]
				if !ok {
					root := "../.."
					if strings.HasPrefix(name, "csn1/") {
						root = compiler
					}
					file, err = (&citationChecker{root: root, files: cache}).source(name)
					if err != nil {
						t.Fatal(err)
					}
				}
			}
			want, err := strconv.Atoi(m[3])
			if err != nil || want < 1 {
				t.Fatal(m[0])
			}
			var match ast.Decl
			for _, d := range file.file.Decls {
				var id string
				switch v := d.(type) {
				case *ast.FuncDecl:
					id = v.Name.Name
					if v.Recv != nil {
						id = strings.TrimPrefix(printed(file.set, v.Recv.List[0].Type), "*") + "." + id
					}
				case *ast.GenDecl:
					if len(v.Specs) > 0 {
						if spec, ok := v.Specs[0].(*ast.ValueSpec); ok {
							id = spec.Names[0].Name
						}
					}
				}
				if id == m[2] {
					if match != nil {
						t.Fatalf("ambiguous %s", m[0])
					}
					match = d
				}
			}
			if match == nil {
				t.Fatalf("missing declaration %s", m[0])
			}
			start, end := file.set.Position(match.Pos()), file.set.Position(match.End())
			got := 0
			for i := start.Line - 1; i < end.Line; i++ {
				if strings.Contains(strings.Join(strings.Fields(file.lines[i]), ""), strings.Join(strings.Fields(m[4]), "")) {
					t.Logf("%s:%d %s", name, i+1, m[2])
					got++
				}
			}
			if got != want {
				t.Errorf("%s matched %d sites", m[0], got)
			}
		}
	}
	if len(checked) == 0 {
		t.Fatal("no structural citations checked")
	}
}
