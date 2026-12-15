package arithaudit

import (
	"go/ast"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Exercise every emitted sender receipt independently of inventory rows. A new
// proof shape must preserve existing generated decoders as well as its fixture.
func TestGeneratedSenderSpanReceipts(t *testing.T) {
	root := filepath.Join("..", "..")
	checker := &citationChecker{root: root, files: auditSnapshot(t).files}
	files, err := filepath.Glob(filepath.Join(root, "ts*", "*", "generated.go"))
	if err != nil {
		t.Fatal(err)
	}
	receipts := 0
	// These two wrappers preserve only the imported value's physical and
	// virtual counts. No local subtraction remains for the scanner to find.
	captured := map[string]string{
		"ts44060/controlmessages/generated.go":       "decodeAdditionalMSRadioAccessCapabilitiesMessageContentMSRadioAccessCapability2",
		"ts44060/radioaccesscapability/generated.go": "decodeMSRadioAccessCapability2IEMSRACapability",
	}
	for _, full := range files {
		name, err := filepath.Rel(root, full)
		if err != nil {
			t.Fatal(err)
		}
		name = filepath.ToSlash(name)
		file, err := checker.source(name)
		if err != nil {
			t.Fatal(err)
		}
		if wrapper, ok := captured[name]; ok {
			for _, decl := range file.file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if ok && fn.Name.Name == wrapper && capturedCapabilitySpan(file, fn) {
					delete(captured, name)
				}
			}
		}
		ast.Inspect(file.file, func(node ast.Node) bool {
			assignment, ok := node.(*ast.AssignStmt)
			if !ok || len(assignment.Lhs) != 1 || len(assignment.Rhs) != 1 {
				return true
			}
			field, ok := assignment.Lhs[0].(*ast.SelectorExpr)
			if !ok {
				return true
			}
			wire, ok := field.X.(*ast.SelectorExpr)
			if !ok || !isName(wire.X, "v") || wire.Sel.Name != "Wire" {
				return true
			}
			expression := ""
			switch field.Sel.Name {
			case "BitsConsumed":
				expression = "r.Position() - senderStart"
			case "ImplicitZeros":
				expression = "r.VirtualBits() - senderVirtual"
			default:
				return true
			}
			receipts++
			position := file.set.Position(assignment.Rhs[0].Pos())
			if err := checker.checkGeneratedResidual(Finding{File: name, Line: position.Line, Column: position.Column, Expression: expression}); err != nil {
				t.Error(err)
			}
			return true
		})
	}
	if receipts != 14 || len(captured) != 0 {
		t.Fatalf("checked %d of 14 sender subtractions, missing captured receipts %v", receipts, captured)
	}
	t.Logf("checked %d sender receipts across %d generated files", receipts, len(files))
}

func TestCapturedCapabilitySpanRejectsChanges(t *testing.T) {
	const source = `package sample
import (
 runtime "github.com/gomaja/go-csn1/runtime"
 msrac "github.com/gomaja/go-csn1/ts24008/msrac"
)
func decodeChild(r *runtime.Reader) (msrac.MSRACapabilityValuePartStruct, error) {
	v, err := msrac.DecodeMSRACapabilityValuePartStructFrom(r)
	if err != nil {return v,err}
	v.Wire = runtime.WireInfo{BitsConsumed: v.Wire.BitsConsumed, ImplicitZeros: v.Wire.ImplicitZeros}
	return v,nil
}`
	for _, tc := range []struct{ name, old, replacement string }{
		{name: "captured counts"},
		{"wrong source", "ts24008/msrac", "ts44060/other"},
		{"substituted reader", "StructFrom(r)", "StructFrom(other)"},
		{"unchecked capture", "err != nil", "false"},
		{"swapped counts", "BitsConsumed: v.Wire.BitsConsumed", "BitsConsumed: v.Wire.ImplicitZeros"},
		{"new subtraction", "ImplicitZeros: v.Wire.ImplicitZeros", "ImplicitZeros: r.VirtualBits()-start"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(source, tc.old) {
				t.Fatal("missing mutation target")
			}
			c, _ := coordinateFindings(t, strings.Replace(source, tc.old, tc.replacement, 1))
			file, err := c.source("sample/generated.go")
			if err != nil {
				t.Fatal(err)
			}
			fn := file.file.Decls[1].(*ast.FuncDecl)
			if capturedCapabilitySpan(file, fn) != (tc.old == "") {
				t.Fatal("unexpected capture proof")
			}
		})
	}
}

// A projection of the two captured counts is safe without an arithmetic
// exception. Reject substitutions even when they introduce no new operation.
func capturedCapabilitySpan(file citationFile, fn *ast.FuncDecl) bool {
	imports := map[string]string{"runtime": "github.com/gomaja/go-csn1/runtime", "msrac": "github.com/gomaja/go-csn1/ts24008/msrac"}
	for _, spec := range file.file.Imports {
		path, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return false
		}
		name := filepath.Base(path)
		if spec.Name != nil {
			name = spec.Name.Name
		}
		if want, ok := imports[name]; ok && path == want {
			delete(imports, name)
		}
	}
	const signature = "func(r*runtime.Reader)(msrac.MSRACapabilityValuePartStruct,error)"
	const body = "{v,err:=msrac.DecodeMSRACapabilityValuePartStructFrom(r)iferr!=nil{returnv,err}v.Wire=runtime.WireInfo{BitsConsumed:v.Wire.BitsConsumed,ImplicitZeros:v.Wire.ImplicitZeros}returnv,nil}"
	return len(imports) == 0 && fn.Recv == nil && generatedWhitespace.ReplaceAllString(emrPrintedNode(file, fn.Type), "") == signature && generatedNodeText(file, fn.Body) == body
}
