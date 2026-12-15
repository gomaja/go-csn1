package arithaudit

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

const modulePath = "github.com/gomaja/go-csn1/"

// One parse supplies the package checker, proof engines and source locations.
// The two size models share syntax but never share type checker state.
type snapshot struct {
	set      *token.FileSet
	files    map[string]citationFile
	packages map[string][]*ast.File
	findings []Finding
}

func parseTree(root string, dirs []string) (*snapshot, error) {
	s := &snapshot{set: token.NewFileSet(), files: map[string]citationFile{}, packages: map[string][]*ast.File{}}
	for _, dir := range dirs {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			name := filepath.ToSlash(rel)
			source, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			file, err := parser.ParseFile(s.set, name, source, 0)
			if err != nil {
				return err
			}
			s.files[name] = citationFile{set: s.set, file: file, source: source, lines: strings.Split(string(source), "\n")}
			pkg := filepath.ToSlash(filepath.Dir(name))
			s.packages[pkg] = append(s.packages[pkg], file)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return s, nil
}

type packageLoader struct {
	s        *snapshot
	arch     string
	std      types.Importer
	cache    map[string]*types.Package
	loading  map[string]bool
	findings []Finding
}

func (l *packageLoader) Import(path string) (*types.Package, error) {
	dir, local := strings.CutPrefix(path, modulePath)
	if !local {
		return l.std.Import(path)
	}
	if pkg := l.cache[dir]; pkg != nil {
		return pkg, nil
	}
	if l.loading[dir] {
		return nil, fmt.Errorf("import cycle at %s", dir)
	}
	l.loading[dir] = true
	defer delete(l.loading, dir)
	files := l.s.packages[dir]
	if len(files) == 0 {
		return nil, fmt.Errorf("missing package %s", dir)
	}
	cfg := types.Config{Importer: l, Sizes: types.SizesFor("gc", l.arch)}
	info := typeInfo()
	pkg, err := cfg.Check(path, l.s.set, files, info)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", dir, l.arch, err)
	}
	l.cache[dir] = pkg
	for _, file := range files {
		name := l.s.set.Position(file.Pos()).Filename
		if strings.HasSuffix(name, "/generated.go") {
			if l.arch == "386" {
				l.findings = append(l.findings, scanPublication(name, l.s.set, file, info)...)
			}
		} else {
			findings, err := scanTyped(name, l.s.set, file, info, cfg.Sizes)
			if err != nil {
				return nil, err
			}
			l.findings = append(l.findings, findings...)
		}
	}
	return pkg, nil
}

func typeInfo() *types.Info {
	return &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{}}
}

// Before republication the old generated packages still depend on the
// runtime in release-evidence.json. Check their complete bodies against
// that exact revision. Missing history is an error, never a partial scan.
func (s *snapshot) publicationRuntime(root string) ([]*ast.File, error) {
	old := false
	for name, file := range s.files {
		if strings.HasSuffix(name, "/generated.go") && bytes.Contains(file.source, []byte("r.PopLimit(old")) {
			old = true
			break
		}
	}
	if !old {
		return nil, nil
	}
	raw, err := os.ReadFile(filepath.Join(root, "release-evidence.json"))
	if err != nil {
		return nil, err
	}
	var evidence struct {
		Runtime struct{ Revision string } `json:"runtime_contract"`
	}
	if err = json.Unmarshal(raw, &evidence); err != nil {
		return nil, err
	}
	rev := evidence.Runtime.Revision
	if len(rev) != 40 || strings.Trim(rev, "0123456789abcdef") != "" {
		return nil, fmt.Errorf("invalid publication runtime revision")
	}
	cmd := exec.Command("git", "archive", rev, "runtime")
	cmd.Dir = root
	data, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("publication needs runtime %s: %w", rev, err)
	}
	archive := tar.NewReader(bytes.NewReader(data))
	var files []*ast.File
	for {
		h, err := archive.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if !strings.HasSuffix(h.Name, ".go") || strings.HasSuffix(h.Name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(s.set, rev+"/"+h.Name, archive, 0)
		if err != nil {
			return nil, err
		}
		files = append(files, file)
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("missing publication runtime %s", rev)
	}
	return files, nil
}

func loadTree(root string, dirs []string) (*snapshot, error) {
	s, err := parseTree(root, dirs)
	if err != nil {
		return nil, err
	}
	published, err := s.publicationRuntime(root)
	if err != nil {
		return nil, err
	}
	for _, arch := range []string{"386", "amd64"} {
		l := &packageLoader{s: s, arch: arch, std: importer.Default(), cache: map[string]*types.Package{}, loading: map[string]bool{}}
		// Always check the working runtime and controlblock together first.
		for _, dir := range []string{"runtime", "ts44060/controlblock"} {
			if s.packages[dir] != nil {
				if _, err = l.Import(modulePath + dir); err != nil {
					return nil, err
				}
			}
		}
		if published != nil {
			config := types.Config{Importer: l.std, Sizes: types.SizesFor("gc", arch)}
			pkg, err := config.Check(modulePath+"runtime", s.set, published, nil)
			if err != nil {
				return nil, err
			}
			l.cache["runtime"] = pkg
		}
		for dir := range s.packages {
			if _, err = l.Import(modulePath + dir); err != nil {
				return nil, err
			}
		}
		s.findings = append(s.findings, l.findings...)
	}
	s.findings, err = mergeModels(s.findings)
	if err != nil {
		return nil, err
	}
	sort.Slice(s.findings, func(i, j int) bool { return s.findings[i].Key() < s.findings[j].Key() })
	return s, nil
}
