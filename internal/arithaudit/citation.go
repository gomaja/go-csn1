package arithaudit

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
)

type citationFile struct {
	set    *token.FileSet
	file   *ast.File
	lines  []string
	source []byte
}

type citationChecker struct {
	root  string
	files map[string]citationFile
}

func (c *citationChecker) source(path string) (citationFile, error) {
	if file, ok := c.files[path]; ok {
		return file, nil
	}
	contents, err := os.ReadFile(filepath.Join(c.root, filepath.FromSlash(path)))
	if err != nil {
		return citationFile{}, err
	}
	set := token.NewFileSet()
	file, err := parser.ParseFile(set, path, contents, 0)
	if err != nil {
		return citationFile{}, err
	}
	result := citationFile{set: set, file: file, lines: strings.Split(string(contents), "\n"), source: contents}
	c.files[path] = result
	return result, nil
}

func functionAt(file citationFile, line int) *ast.FuncDecl {
	for _, decl := range file.file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if ok && file.set.Position(fn.Pos()).Line <= line && line <= file.set.Position(fn.End()).Line {
			return fn
		}
	}
	return nil
}
