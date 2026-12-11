package closegrain

import (
	"fmt"
	"go/ast"
	"go/token"
	"slices"
)

type evaluation struct {
	s      state
	values []value
}

func one(s state, output ...value) []evaluation {
	return []evaluation{{s, output}}
}

func unknown(s state, n int) []evaluation {
	return one(s, make([]value, n)...)
}

func (v invocation) unsupported(pos token.Pos, message string) []evaluation {
	v.e.incomplete(v.f.name, pos, "unsupported", message)
	return nil
}

func (v invocation) bounded(rows []evaluation, pos token.Pos) []evaluation {
	if len(rows) > v.e.options.MaxStates {
		v.e.incomplete(v.f.name, pos, "limit", "expression state budget reached")
		return rows[:v.e.options.MaxStates]
	}
	return rows
}

func (v invocation) evalList(s state, exprs []ast.Expr, expected int, pos token.Pos) []evaluation {
	if len(exprs) > maxVariables || expected > maxVariables {
		v.e.incomplete(v.f.name, pos, "limit", "expression tuple size limit reached")
		return nil
	}
	if len(exprs) == 1 {
		return v.eval(s, exprs[0], expected)
	}
	if len(exprs) != expected {
		return v.unsupported(pos, "unsupported expression arity")
	}
	rows := one(s)
	for _, expr := range exprs {
		var results []evaluation
		for _, row := range rows {
			for _, out := range v.eval(row.s, expr, 1) {
				out.values = append(slices.Clone(row.values), out.values...)
				results = append(results, out)
				if len(results) > v.e.options.MaxStates {
					break
				}
			}
			if len(results) > v.e.options.MaxStates {
				break
			}
		}
		rows = v.bounded(results, expr.Pos())
	}
	return rows
}

func (v invocation) eval(s state, expr ast.Expr, expected int) []evaluation {
	if !v.consume(expr.Pos()) {
		return nil
	}
	switch x := expr.(type) {
	case *ast.CallExpr:
		return v.call(s, x, expected)
	case *ast.ParenExpr:
		return v.eval(s, x.X, expected)
	}
	if expected != 1 {
		return v.unsupported(expr.Pos(), "non-call expression does not produce this tuple arity")
	}
	switch x := expr.(type) {
	case *ast.Ident:
		if slot, ok := v.f.bindings[x]; ok {
			return one(s, s.locals[slot])
		}
		if v.e.packageNames[x.Name] {
			return unknown(s, 1)
		}
		switch x.Name {
		case "nil":
			return one(s, value{kind: vNil})
		case "true":
			return one(s, value{kind: vTrue})
		case "false":
			return one(s, value{kind: vFalse})
		default:
			return unknown(s, 1)
		}
	case *ast.BasicLit:
		return unknown(s, 1)
	case *ast.BinaryExpr:
		if x.Op == token.LAND || x.Op == token.LOR {
			return v.logical(s, x)
		}
		rows := v.evalList(s, []ast.Expr{x.X, x.Y}, 2, x.Pos())
		for i := range rows {
			result := value{}
			if x.Op == token.EQL || x.Op == token.NEQ {
				result = equality(rows[i].values[0], rows[i].values[1])
				if x.Op == token.NEQ {
					result = invert(result)
				}
			}
			rows[i].values = []value{result}
		}
		return rows
	case *ast.UnaryExpr:
		if x.Op == token.AND || x.Op == token.ARROW {
			return v.unsupported(x.Pos(), "address-taking and channel receives are outside the subset")
		}
		rows := v.eval(s, x.X, 1)
		for i := range rows {
			if x.Op == token.NOT {
				rows[i].values[0] = invert(rows[i].values[0])
			} else {
				rows[i].values[0] = value{}
			}
		}
		return rows
	case *ast.SelectorExpr:
		rows := v.eval(s, x.X, 1)
		return v.opaque(rows, x.Pos(), 1, "stored field or method value on a tracked file")
	case *ast.IndexExpr:
		rows := v.evalList(s, []ast.Expr{x.X, x.Index}, 2, x.Pos())
		return v.opaque(rows, x.Pos(), 1, "indexing involving a tracked file")
	case *ast.SliceExpr:
		elements := []ast.Expr{x.X}
		for _, bound := range []ast.Expr{x.Low, x.High, x.Max} {
			if bound != nil {
				elements = append(elements, bound)
			}
		}
		rows := v.evalList(s, elements, len(elements), x.Pos())
		return v.opaque(rows, x.Pos(), 1, "slicing involving a tracked file")
	case *ast.CompositeLit:
		var elements []ast.Expr
		for _, elem := range x.Elts {
			if kv, ok := elem.(*ast.KeyValueExpr); ok {
				elements = append(elements, kv.Key, kv.Value)
			} else {
				elements = append(elements, elem)
			}
		}
		rows := v.evalList(s, elements, len(elements), x.Pos())
		return v.opaque(rows, x.Pos(), 1, "resource stored in a composite literal")
	case *ast.ArrayType, *ast.MapType, *ast.ChanType:
		// Static type expressions used by make, new or conversions have no resource effect.
		return unknown(s, 1)
	default:
		return v.unsupported(x.Pos(), fmt.Sprintf("expression %T is outside the subset", x))
	}
}

func equality(a, b value) value {
	if a.kind == vUnknown || b.kind == vUnknown {
		return value{}
	}
	if a.kind == vNil || b.kind == vNil {
		if a.kind == b.kind {
			return value{kind: vTrue}
		}
		return value{kind: vFalse}
	}
	if a.kind == vHandle && b.kind == vHandle {
		if a.id == b.id {
			return value{kind: vTrue}
		}
		return value{kind: vFalse}
	}
	if (a.kind == vTrue || a.kind == vFalse) && (b.kind == vTrue || b.kind == vFalse) {
		if a.kind == b.kind {
			return value{kind: vTrue}
		}
		return value{kind: vFalse}
	}
	return value{}
}

func invert(a value) value {
	switch a.kind {
	case vFalse:
		return value{kind: vTrue}
	case vTrue:
		return value{kind: vFalse}
	default:
		return value{}
	}
}

func (v invocation) logical(s state, x *ast.BinaryExpr) []evaluation {
	stop := vFalse
	if x.Op == token.LOR {
		stop = vTrue
	}
	var out []evaluation
	for _, left := range v.eval(s, x.X, 1) {
		l := left.values[0].kind
		if l == stop || l == vUnknown {
			short := left.s
			if l == vUnknown {
				short = short.clone()
				short.speculative = true
				v.refineBool(&short, x.X, stop == vTrue)
			}
			out = append(out, evaluation{short, []value{{kind: stop}}})
		}
		if l != stop {
			right := left.s.clone()
			if l == vUnknown {
				right.speculative = true
				v.refineBool(&right, x.X, stop != vTrue)
			}
			out = append(out, v.eval(right, x.Y, 1)...)
		}
		if len(out) > v.e.options.MaxStates {
			break
		}
	}
	return v.bounded(out, x.Pos())
}

func (v invocation) refineBool(s *state, expr ast.Expr, isTrue bool) {
	switch x := expr.(type) {
	case *ast.ParenExpr:
		v.refineBool(s, x.X, isTrue)
	case *ast.UnaryExpr:
		if x.Op == token.NOT {
			v.refineBool(s, x.X, !isTrue)
		}
	case *ast.Ident:
		if slot, ok := v.f.bindings[x]; ok {
			s.locals[slot] = value{kind: vFalse}
			if isTrue {
				s.locals[slot].kind = vTrue
			}
		}
	}
}

func (v invocation) opaque(rows []evaluation, pos token.Pos, count int, message string) []evaluation {
	out := rows[:0]
	for _, row := range rows {
		if slices.ContainsFunc(row.values, func(x value) bool { return x.kind == vHandle }) {
			v.unsupported(pos, message)
			continue
		}
		row.values = make([]value, count)
		out = append(out, row)
	}
	return out
}

var acquire = map[string]bool{"Open": true, "OpenFile": true, "Create": true, "CreateTemp": true}

var methods = map[string]bool{
	"Close": true, "Read": true, "ReadAt": true, "Write": true, "WriteAt": true,
	"WriteString": true, "Seek": true, "Stat": true, "Sync": true, "Truncate": true,
	"ReadDir": true, "Readdir": true, "Readdirnames": true, "Name": true,
}

func (v invocation) call(s state, call *ast.CallExpr, expected int) []evaluation {
	pos := call.Pos()
	if call.Ellipsis.IsValid() {
		return v.unsupported(pos, "variadic expansions are outside the subset")
	}
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		if callee := v.f.direct(v.e.funcs, fn); callee != nil {
			rows := v.evalList(s, call.Args, len(callee.params), pos)
			return v.summarize(rows, callee, expected, pos)
		}
		if fn.Name == "panic" {
			return v.unsupported(pos, "panic unwinding is outside the subset")
		}
		if _, found := v.f.bindings[fn]; found {
			return v.unsupported(pos, "indirect calls through local variables are outside the subset")
		}
	case *ast.SelectorExpr:
		if v.f.osFunction(fn) {
			if acquire[fn.Sel.Name] {
				return v.open(s, call, expected)
			}
			if fn.Sel.Name == "NewFile" || fn.Sel.Name == "Exit" {
				return v.unsupported(pos, "os."+fn.Sel.Name+" is outside the supported file model")
			}
		}
		// Evaluate the receiver before arguments. Method arguments can contain
		// helper calls that change the receiver's capability state.
		exprs := append([]ast.Expr{fn.X}, call.Args...)
		rows := v.evalList(s, exprs, len(exprs), pos)
		if methods[fn.Sel.Name] {
			for i := range rows {
				rows[i].s = rows[i].s.clone()
			}
			var out []evaluation
			for _, row := range rows {
				if slices.ContainsFunc(row.values[1:], func(x value) bool { return x.kind == vHandle }) {
					v.unsupported(pos, "tracked file passed as an argument to a method")
					continue
				}
				if v.fileOp(&row.s, row.values[0], pos, fn.Sel.Name) {
					row.values = make([]value, expected)
					out = append(out, row)
				}
			}
			return out
		}
		return v.opaque(rows, pos, expected, "unmodeled method called with a tracked file receiver or argument")
	case *ast.FuncLit:
		return v.unsupported(pos, "closure calls are outside the subset")
	case *ast.ArrayType:
		// Scalar or byte slice conversion. Its inputs still run in order.
	default:
		return v.unsupported(pos, "indirect or generic call target is outside the subset")
	}
	rows := v.evalList(s, call.Args, len(call.Args), pos)
	return v.opaque(rows, pos, expected, "file passed to an opaque call; its ownership effect is unknown")
}

func (f *function) direct(functions map[string]*function, id *ast.Ident) *function {
	if _, bound := f.bindings[id]; bound {
		return nil
	}
	return functions[id.Name]
}

func (f *function) osFunction(fn *ast.SelectorExpr) bool {
	pkg, ok := fn.X.(*ast.Ident)
	if !ok || f.osAlias == "" || pkg.Name != f.osAlias {
		return false
	}
	_, shadowed := f.bindings[pkg]
	return !shadowed
}

func (v invocation) open(s state, call *ast.CallExpr, expected int) []evaluation {
	pos := call.Pos()
	if expected != 0 && expected != 2 {
		return v.unsupported(pos, "file acquisition expects two results")
	}
	rows := v.evalList(s, call.Args, len(call.Args), pos)
	rows = v.opaque(rows, pos, 0, "file passed as an acquisition argument")
	var out []evaluation
	for _, row := range rows {
		if len(row.s.files) >= maxResources {
			v.e.incomplete(v.f.name, pos, "limit", "live file capability limit reached")
			continue
		}
		yes, no := row.s.clone(), row.s
		handle := yes.hold(resource{open: true, owned: true, origin: pos})
		yes.note(pos, "file acquisition succeeds")
		no.note(pos, "file acquisition fails")
		onSuccess := []value{handle, {kind: vNil}}
		onFailure := []value{{kind: vNil}, {kind: vNonNil}}
		out = append(out, evaluation{yes, onSuccess[:expected]}, evaluation{no, onFailure[:expected]})
		if len(out) > v.e.options.MaxStates {
			break
		}
	}
	return v.bounded(out, pos)
}

func (v invocation) summarize(rows []evaluation, callee *function, expected int, pos token.Pos) []evaluation {
	if v.e.active[callee.name] {
		return v.unsupported(pos, "recursive calls are outside the summary model")
	}
	if v.depth >= maxCallDepth {
		v.e.incomplete(v.f.name, pos, "limit", "summary call depth limit reached")
		return nil
	}
	if expected != 0 && expected != len(callee.results) {
		return v.unsupported(pos, "local call result arity is outside the subset")
	}
	var out []evaluation
	for _, row := range rows {
		input, caller := arguments(row.s, row.values)
		route := row.s
		route.note(pos, "calls "+callee.name)
		for _, result := range v.e.run(callee, input, route.trace, v.depth+1) {
			s := row.s.clone()
			s.speculative = s.speculative || result.speculative
			s.note(pos, "applies "+callee.name+" file summary")
			ids := make([]int, len(result.files)+1)
			for i, id := range caller {
				ids[i+1] = id
				dst := &s.files[id-1]
				if dst.open && !result.files[i].open {
					dst.open, dst.closedAt = false, result.files[i].closedAt
				}
			}
			if len(s.files)+len(result.files)-len(caller) > maxResources {
				v.e.incomplete(v.f.name, pos, "limit", "returned files exceed the live capability limit")
				continue
			}
			for i, r := range result.files[len(caller):] {
				ids[len(caller)+i+1] = s.hold(r).id
			}
			values := slices.Clone(result.values[:expected])
			for i, r := range values {
				if r.kind == vHandle {
					values[i].id = ids[r.id]
				}
			}
			out = append(out, evaluation{s, values})
			if len(out) > v.e.options.MaxStates {
				break
			}
		}
		if len(out) > v.e.options.MaxStates {
			break
		}
	}
	return v.bounded(out, pos)
}

func (v invocation) fileOp(s *state, handle value, pos token.Pos, name string) bool {
	if handle.kind != vHandle && handle.kind != vNil {
		v.unsupported(pos, "cannot resolve "+name+" receiver to a modeled file")
		return false
	}
	v.e.observe(v.f.name, pos, "nil-file", handle.kind == vNil,
		name+" runs without a successfully acquired file", *s)
	code := "use-after-close"
	if name == "Close" {
		code = "double-close"
	}
	if handle.kind == vNil {
		v.e.observe(v.f.name, pos, code, false, "", *s)
		return true
	}
	r := &s.files[handle.id-1]
	v.e.observe(v.f.name, pos, code, !r.open && name != "Name", name+" uses an already closed file", *s,
		point{r.origin, "file was acquired here"}, point{r.closedAt, "file was closed here"})
	if name == "Close" && r.open {
		r.open, r.closedAt = false, pos
	}
	return true
}
