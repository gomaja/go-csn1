package arithaudit

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"go/ast"
	"go/constant"
	"go/format"
	"go/token"
	"go/types"
	"math/big"
	"strconv"
)

// The two type checkers must account for the same operation at each site.
func mergeModels(all []Finding) ([]Finding, error) {
	seen := map[string]int{}
	var result []Finding
	for _, f := range all {
		if f.Model == "" {
			result = append(result, f)
			continue
		}
		key := f.Key()
		i, ok := seen[key]
		if !ok {
			seen[key] = len(result)
			result = append(result, f)
			continue
		}
		a := &result[i]
		if a.Model != "32" || f.Model != "64" || a.Declaration != f.Declaration {
			return nil, fmt.Errorf("ambiguous arithmetic anchor %s", key)
		}
		a.Model = "32/64"
		if a.Proof != f.Proof {
			a.Proof = "32=" + a.Proof + " 64=" + f.Proof
		}
	}
	for _, f := range result {
		if f.Model != "" && f.Model != "32/64" {
			return nil, fmt.Errorf("missing architecture at %s", f.Key())
		}
	}
	return result, nil
}

func printed(set *token.FileSet, n ast.Node) string {
	var b bytes.Buffer
	if err := format.Node(&b, set, n); err != nil {
		panic(err)
	}
	return b.String()
}

type proofContext struct {
	info  *types.Info
	sizes types.Sizes
	body  *ast.BlockStmt
	set   *token.FileSet
}

func scanTyped(name string, set *token.FileSet, file *ast.File, info *types.Info, sizes types.Sizes) ([]Finding, error) {
	var out []Finding
	model := strconv.FormatInt(8*sizes.Sizeof(types.Typ[types.Int]), 10)
	for _, decl := range file.Decls {
		ctx := proofContext{info: info, sizes: sizes, set: set}
		var anchor string
		switch d := decl.(type) {
		case *ast.FuncDecl:
			ctx.body = d.Body
			anchor = d.Name.Name
			if d.Recv != nil {
				anchor = printed(set, d.Recv.List[0].Type) + "." + anchor
			}
		case *ast.GenDecl:
			if d.Tok == token.IMPORT {
				continue
			}
			anchor = d.Tok.String()
			if len(d.Specs) > 0 {
				switch spec := d.Specs[0].(type) {
				case *ast.ValueSpec:
					anchor += "." + spec.Names[0].Name
				case *ast.TypeSpec:
					anchor += "." + spec.Name.Name
				}
			}
		}
		var fingerprint string
		var failure error
		ast.Inspect(decl, func(n ast.Node) bool {
			if failure != nil {
				return false
			}
			x, kind := operation(n, info)
			if x == nil {
				return true
			}
			t := info.TypeOf(x)
			if t == nil {
				failure = fmt.Errorf("missing type at %s", set.Position(n.Pos()))
				return false
			}
			if !integerExpr(info, x) || info.Types[x].Value != nil {
				return true
			}
			pos := set.Position(n.Pos())
			proof := ctx.prove(n, x)
			if proof == "" {
				// For non-local invariants pin the reviewed declaration, not
				// its line numbers. Changes require explicit renewed review.
				if fingerprint == "" {
					text := printed(set, decl)
					fingerprint = fmt.Sprintf("%x", sha256.Sum256([]byte(text)))[:20]
				}
				proof = "review:" + fingerprint
			}
			out = append(out, Finding{File: name, Line: pos.Line, Column: pos.Column, Kind: kind, Expression: printed(set, n), Declaration: anchor, Model: model, Proof: proof})
			return true
		})
		if failure != nil {
			return nil, failure
		}
	}
	return out, nil
}

func operation(n ast.Node, info *types.Info) (ast.Expr, string) {
	switch v := n.(type) {
	case *ast.BinaryExpr:
		switch v.Op {
		case token.ADD, token.SUB, token.MUL, token.QUO, token.REM, token.SHL, token.SHR, token.AND, token.OR, token.XOR, token.AND_NOT:
			return v, "arithmetic"
		}
	case *ast.UnaryExpr:
		if v.Op == token.SUB || v.Op == token.XOR {
			return v, "unary"
		}
	case *ast.IncDecStmt:
		return v.X, "arithmetic"
	case *ast.AssignStmt:
		if v.Tok != token.ASSIGN && v.Tok != token.DEFINE {
			return v.Lhs[0], "arithmetic"
		}
	case *ast.CallExpr:
		if len(v.Args) == 1 && info.Types[v.Fun].IsType() {
			return v, "conversion"
		}
	}
	return nil, ""
}

type interval struct{ lo, hi *big.Int }

func (c proofContext) bounds(t types.Type) interval {
	b, ok := t.Underlying().(*types.Basic)
	if !ok || b.Info()&types.IsInteger == 0 || b.Info()&types.IsUntyped != 0 {
		return interval{}
	}
	width := uint(c.sizes.Sizeof(t) * 8)
	lo := big.NewInt(0)
	if b.Info()&types.IsUnsigned == 0 {
		width--
		lo.Neg(new(big.Int).Lsh(big.NewInt(1), width))
	}
	return interval{lo, new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), width), big.NewInt(1))}
}

func literal(info *types.Info, e ast.Expr) *big.Int {
	v := info.Types[e].Value
	if v == nil || v.Kind() != constant.Int {
		return nil
	}
	n, _ := new(big.Int).SetString(v.ExactString(), 10)
	return n
}

func (c proofContext) operand(e ast.Expr, at token.Pos) interval {
	if n := literal(c.info, e); n != nil {
		return interval{n, n}
	}
	r := c.bounds(c.info.TypeOf(e))
	if r.lo == nil {
		return r
	}
	switch x := ast.Unparen(e).(type) {
	case *ast.Ident:
		return c.guarded(x, at, r)
	case *ast.BinaryExpr:
		// A mask cannot contribute bits beyond a nonnegative constant.
		k := literal(c.info, x.Y)
		if k == nil {
			break
		}
		if x.Op == token.AND && k.Sign() >= 0 {
			r.lo, r.hi = big.NewInt(0), k
		}
		if x.Op == token.REM && k.Sign() > 0 {
			limit := new(big.Int).Sub(k, big.NewInt(1))
			left := c.operand(x.X, at)
			if left.lo != nil && left.lo.Sign() >= 0 {
				r.lo = big.NewInt(0)
			} else {
				r.lo = new(big.Int).Neg(limit)
			}
			r.hi = limit
		}
	case *ast.CallExpr:
		id, ok := x.Fun.(*ast.Ident)
		if !ok || c.info.Uses[id] != types.Universe.Lookup(id.Name) {
			break
		}
		switch id.Name {
		case "len", "cap":
			r.lo = big.NewInt(0)
		case "min", "max":
			for _, arg := range x.Args {
				b := c.operand(arg, at)
				if b.lo == nil {
					continue
				}
				if id.Name == "min" && b.hi.Cmp(r.hi) < 0 {
					r.hi = b.hi
				}
				if id.Name == "max" && b.lo.Cmp(r.lo) > 0 {
					r.lo = b.lo
				}
			}
		}
	}
	return r
}

// Admit only direct, dominating early returns. A write, address escape,
// closure, label, or alternate control path kills the proof. Typed identity
// keeps a shadowed name from inheriting another object's range.
func (c proofContext) guarded(id *ast.Ident, at token.Pos, full interval) interval {
	if c.body == nil {
		return full
	}
	obj := c.info.ObjectOf(id)
	if obj == nil || obj.Pkg() == nil || obj.Parent() == obj.Pkg().Scope() {
		return full
	}
	r := full
	blocked := false
	ast.Inspect(c.body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.LabeledStmt, *ast.BranchStmt:
			blocked = true
		case *ast.UnaryExpr:
			if target, ok := ast.Unparen(x.X).(*ast.Ident); x.Op == token.AND && ok && c.info.ObjectOf(target) == obj {
				blocked = true
			}
		case *ast.SelectorExpr:
			// A method value on a named integer can take its address implicitly.
			if refers(c.info, x.X, obj) {
				blocked = true
			}
		case *ast.FuncLit:
			if refers(c.info, x, obj) {
				blocked = true
			}
		}
		return !blocked
	})
	if blocked {
		return full
	}
	for _, stmt := range c.body.List {
		if stmt.Pos() >= at {
			break
		}
		if stmt.End() >= at {
			// A top-level expression can have no intervening assignments.
			switch s := stmt.(type) {
			case *ast.IfStmt:
				if s.Init == nil && at >= s.Cond.Pos() && at < s.Cond.End() {
					return r
				}
			case *ast.ReturnStmt, *ast.AssignStmt, *ast.ExprStmt, *ast.IncDecStmt:
				return r
			}
			return full
		}
		if changed(c.info, stmt, obj) {
			r = full
			continue
		}
		g, ok := stmt.(*ast.IfStmt)
		if !ok || g.Init != nil || g.Else != nil || len(g.Body.List) != 1 {
			continue
		}
		if _, ok := g.Body.List[0].(*ast.ReturnStmt); !ok {
			continue
		}
		r = c.reject(g.Cond, obj, r)
	}
	return r
}

func refers(info *types.Info, n ast.Node, obj types.Object) bool {
	found := false
	ast.Inspect(n, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && info.ObjectOf(id) == obj {
			found = true
		}
		return !found
	})
	return found
}

func changed(info *types.Info, n ast.Node, obj types.Object) bool {
	written := false
	ast.Inspect(n, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.AssignStmt:
			for _, lhs := range v.Lhs {
				if refers(info, lhs, obj) {
					written = true
				}
			}
		case *ast.IncDecStmt:
			written = refers(info, v.X, obj)
		case *ast.RangeStmt:
			written = v.Tok == token.ASSIGN && refers(info, v, obj)
		}
		return !written
	})
	return written
}

func (c proofContext) reject(cond ast.Expr, obj types.Object, r interval) interval {
	b, ok := ast.Unparen(cond).(*ast.BinaryExpr)
	if !ok {
		return r
	}
	if b.Op == token.LOR {
		return c.reject(b.Y, obj, c.reject(b.X, obj, r))
	}
	id, ok := b.X.(*ast.Ident)
	n := literal(c.info, b.Y)
	if !ok || c.info.ObjectOf(id) != obj || n == nil {
		return r
	}
	switch b.Op {
	case token.LEQ:
		n.Add(n, big.NewInt(1))
		fallthrough
	case token.LSS:
		if n.Cmp(r.lo) > 0 {
			r.lo = n
		}
	case token.GEQ:
		n.Sub(n, big.NewInt(1))
		fallthrough
	case token.GTR:
		if n.Cmp(r.hi) < 0 {
			r.hi = n
		}
	}
	return r
}

func (r interval) fits(dest interval) bool {
	return r.lo != nil && dest.lo != nil && r.lo.Cmp(r.hi) <= 0 && r.lo.Cmp(dest.lo) >= 0 && r.hi.Cmp(dest.hi) <= 0
}

func (c proofContext) prove(n ast.Node, x ast.Expr) string {
	dest := c.bounds(c.info.TypeOf(x))
	if dest.lo == nil {
		return ""
	}
	var left, right interval
	var op token.Token
	switch v := n.(type) {
	case *ast.CallExpr:
		if c.operand(v.Args[0], n.Pos()).fits(dest) {
			return "exact-conversion"
		}
		return ""
	case *ast.UnaryExpr:
		if v.Op == token.XOR {
			return "bitwise"
		}
		left = interval{big.NewInt(0), big.NewInt(0)}
		right = c.operand(v.X, n.Pos())
		op = token.SUB
	case *ast.IncDecStmt:
		left = c.operand(v.X, n.Pos())
		right = interval{big.NewInt(1), big.NewInt(1)}
		op = token.ADD
		if v.Tok == token.DEC {
			op = token.SUB
		}
	case *ast.BinaryExpr:
		left, right, op = c.operand(v.X, n.Pos()), c.operand(v.Y, n.Pos()), v.Op
	case *ast.AssignStmt:
		left, right, op = c.operand(v.Lhs[0], n.Pos()), c.operand(v.Rhs[0], n.Pos()), v.Tok-token.ADD_ASSIGN+token.ADD
	}
	if left.lo == nil || right.lo == nil || left.lo.Cmp(left.hi) > 0 || right.lo.Cmp(right.hi) > 0 {
		return ""
	}
	for _, a := range []*big.Int{left.lo, left.hi} {
		for _, b := range []*big.Int{right.lo, right.hi} {
			z := new(big.Int)
			switch op {
			case token.ADD:
				z.Add(a, b)
			case token.SUB:
				z.Sub(a, b)
			case token.MUL:
				z.Mul(a, b)
			case token.QUO, token.REM:
				if right.lo.Sign() <= 0 && right.hi.Sign() >= 0 {
					return ""
				}
				z.Quo(a, b)
			case token.SHL, token.SHR:
				if b.Sign() < 0 || !b.IsUint64() || b.Uint64() > 64 {
					return ""
				}
				if op == token.SHL {
					z.Lsh(a, uint(b.Uint64()))
				} else {
					z.Rsh(a, uint(b.Uint64()))
				}
			case token.AND, token.OR, token.XOR, token.AND_NOT:
				return "bitwise"
			default:
				return ""
			}
			if z.Cmp(dest.lo) < 0 || z.Cmp(dest.hi) > 0 {
				return ""
			}
		}
	}
	return "integer-range"
}
