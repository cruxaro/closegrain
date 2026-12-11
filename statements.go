package closegrain

import (
	"go/ast"
	"go/token"
)

func (v invocation) execute(s state, n instruction) []state {
	switch stmt := n.node.(type) {
	case *ast.AssignStmt:
		return v.assign(v.evalList(s, stmt.Rhs, len(stmt.Lhs), n.pos), stmt.Lhs, n.pos)
	case *ast.DeclStmt:
		states := []state{s}
		for _, spec := range stmt.Decl.(*ast.GenDecl).Specs {
			decl := spec.(*ast.ValueSpec)
			lhs := make([]ast.Expr, len(decl.Names))
			for i, id := range decl.Names {
				lhs[i] = id
			}
			var next []state
			for _, s := range states {
				var rows []evaluation
				if len(decl.Values) == 0 {
					values := make([]value, len(lhs))
					for i := range values {
						values[i] = zeroValue(decl.Type, v.f.osAlias)
					}
					rows = one(s, values...)
				} else {
					rows = v.evalList(s, decl.Values, len(lhs), n.pos)
				}
				next = append(next, v.assign(rows, lhs, n.pos)...)
				if len(next) > v.e.options.MaxStates {
					v.e.incomplete(v.f.name, n.pos, "limit", "declaration state budget reached")
					next = next[:v.e.options.MaxStates]
					break
				}
			}
			states = next
		}
		return states
	case *ast.ExprStmt:
		if call, ok := stmt.X.(*ast.CallExpr); ok {
			return statesOf(v.eval(s, call, 0))
		}
		v.unsupported(n.pos, "only call expression statements are modeled")
	case *ast.IncDecStmt:
		if id, ok := stmt.X.(*ast.Ident); ok {
			if slot, found := v.f.bindings[id]; found {
				s.locals[slot] = value{}
				return []state{s}
			}
		}
		v.unsupported(n.pos, "only local scalar increments are modeled")
	case *ast.DeferStmt:
		sel, ok := stmt.Call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Close" || len(stmt.Call.Args) != 0 {
			v.unsupported(n.pos, "only defer file.Close() is modeled")
			return nil
		}
		var out []state
		for _, row := range v.eval(s, sel.X, 1) {
			handle := row.values[0]
			if handle.kind != vHandle && handle.kind != vNil {
				v.unsupported(n.pos, "deferred Close receiver is unknown")
				continue
			}
			if len(row.s.defers) == maxDeferred {
				v.e.incomplete(v.f.name, n.pos, "limit", "deferred Close registration limit reached")
				continue
			}
			s := row.s.clone()
			s.defers = append(s.defers, deferred{handle, n.pos})
			s.note(n.pos, "defer captures this file capability")
			out = append(out, s)
		}
		return out
	}
	return nil
}

func statesOf(rows []evaluation) []state {
	out := make([]state, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.s)
	}
	return out
}

func (v invocation) assign(rows []evaluation, lhs []ast.Expr, pos token.Pos) []state {
	var out []state
	for _, row := range rows {
		s := row.s.clone()
		for i, x := range lhs {
			id, ok := x.(*ast.Ident)
			if !ok {
				v.unsupported(pos, "assignment through a field, index, or pointer is outside the subset")
				return nil
			}
			if id.Name == "_" {
				continue
			}
			slot, exists := v.f.bindings[id]
			if !exists {
				v.unsupported(pos, "assignment to a package-level or unresolved variable is outside the subset")
				return nil
			}
			s.locals[slot] = row.values[i]
		}
		out = append(out, s)
	}
	return out
}
