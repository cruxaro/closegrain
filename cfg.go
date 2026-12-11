package closegrain

import (
	"fmt"
	"go/ast"
	"go/token"
)

type operation uint8

const (
	nop operation = iota
	assignOp
	declOp
	exprOp
	deferOp
	testOp
	clearOp
	returnOp
	unsupportedOp
)

var operationNames = [...]string{"join", "assign", "declare", "expression", "defer", "branch", "scope-exit", "return", "unsupported"}

type edge struct {
	to     int
	branch int8 // 0 unconditional, 1 true, -1 false
}

type instruction struct {
	op     operation
	node   ast.Node
	pos    token.Pos
	edges  []edge
	locals []int
	reason string
}

type parameter struct {
	slot int // -1 for unnamed or blank
	file bool
	zero value
}

type function struct {
	name      string
	osAlias   string
	entry     int
	nodes     []instruction
	bindings  map[*ast.Ident]int
	params    []parameter
	results   []parameter
	variables int
}

func (f *function) graph(location func(token.Pos) Location) Graph {
	g := Graph{Function: f.name, Entry: f.entry}
	for i, n := range f.nodes {
		result := Node{ID: i, Kind: operationNames[n.op], Location: location(n.pos)}
		for _, next := range n.edges {
			to := Edge{To: next.to}
			if next.branch == 1 {
				to.Branch = "true"
			} else if next.branch == -1 {
				to.Branch = "false"
			}
			result.Edges = append(result.Edges, to)
		}
		g.Nodes = append(g.Nodes, result)
	}
	return g
}

type lexicalScope struct {
	names map[string]int
	slots []int
}

type loopTarget struct {
	depth int
	end   int
	post  int
}

type builder struct {
	f      *function
	scopes []lexicalScope
	loops  []loopTarget
}

func lower(decl *ast.FuncDecl, osAlias string) *function {
	f := &function{name: decl.Name.Name, osAlias: osAlias, bindings: make(map[*ast.Ident]int)}
	b := &builder{f: f}
	b.push()
	f.params = b.parameters(decl.Type.Params)
	f.results = b.parameters(decl.Type.Results)
	f.entry = b.add(nop, nil, decl.Pos())
	out := b.block(decl.Body.List, []int{f.entry})
	b.connect(out, b.add(returnOp, nil, decl.Body.Rbrace))
	return f
}

func (b *builder) parameters(fields *ast.FieldList) []parameter {
	if fields == nil {
		return nil
	}
	var out []parameter
	for _, field := range fields.List {
		p := parameter{slot: -1, file: fileType(field.Type, b.f.osAlias), zero: zeroValue(field.Type, b.f.osAlias)}
		if len(field.Names) == 0 {
			out = append(out, p)
		}
		for _, id := range field.Names {
			p.slot = b.declare(id)
			out = append(out, p)
		}
	}
	return out
}

func fileType(expr ast.Expr, alias string) bool {
	star, ok := expr.(*ast.StarExpr)
	if !ok || alias == "" {
		return false
	}
	sel, ok := star.X.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == alias && sel.Sel.Name == "File"
}

func zeroValue(expr ast.Expr, alias string) value {
	if name, ok := expr.(*ast.Ident); ok {
		if name.Name == "error" {
			return value{kind: vNil}
		}
		if name.Name == "bool" {
			return value{kind: vFalse}
		}
	}
	if fileType(expr, alias) {
		return value{kind: vNil}
	}
	return value{}
}

func (b *builder) add(op operation, node ast.Node, pos token.Pos) int {
	id := len(b.f.nodes)
	b.f.nodes = append(b.f.nodes, instruction{op: op, node: node, pos: pos})
	return id
}

func (b *builder) connect(from []int, to int) {
	for _, id := range from {
		b.f.nodes[id].edges = append(b.f.nodes[id].edges, edge{to: to})
	}
}

func (b *builder) push() {
	b.scopes = append(b.scopes, lexicalScope{names: make(map[string]int)})
}

func (b *builder) clear(from []int, depth int, pos token.Pos) []int {
	var locals []int
	for _, scope := range b.scopes[depth:] {
		locals = append(locals, scope.slots...)
	}
	if len(locals) == 0 {
		return from
	}
	n := b.add(clearOp, nil, pos)
	b.f.nodes[n].locals = locals
	b.connect(from, n)
	return []int{n}
}

func (b *builder) pop(from []int, pos token.Pos) []int {
	depth := len(b.scopes) - 1
	out := b.clear(from, depth, pos)
	b.scopes = b.scopes[:depth]
	return out
}

func (b *builder) declare(id *ast.Ident) int {
	if id.Name == "_" {
		return -1
	}
	scope := &b.scopes[len(b.scopes)-1]
	slot := b.f.variables
	b.f.variables++
	b.f.bindings[id] = slot
	scope.names[id.Name] = slot
	scope.slots = append(scope.slots, slot)
	return slot
}

func (b *builder) bind(node ast.Node) {
	if node == nil {
		return
	}
	ast.Inspect(node, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.SelectorExpr:
			b.bind(x.X)
			return false
		case *ast.Ident:
			for i := len(b.scopes) - 1; i >= 0; i-- {
				if slot, ok := b.scopes[i].names[x.Name]; ok {
					b.f.bindings[x] = slot
					break
				}
			}
		}
		return true
	})
}

func (b *builder) block(list []ast.Stmt, from []int) []int {
	for _, stmt := range list {
		from = b.statement(stmt, from)
	}
	return from
}

func (b *builder) braced(block *ast.BlockStmt, from []int) []int {
	b.push()
	return b.pop(b.block(block.List, from), block.Rbrace)
}

func (b *builder) one(op operation, stmt ast.Stmt, from []int) []int {
	n := b.add(op, stmt, stmt.Pos())
	b.connect(from, n)
	return []int{n}
}

func (b *builder) statement(stmt ast.Stmt, from []int) []int {
	switch s := stmt.(type) {
	case *ast.BlockStmt:
		return b.braced(s, from)
	case *ast.EmptyStmt:
		return from
	case *ast.AssignStmt:
		if s.Tok != token.ASSIGN && s.Tok != token.DEFINE {
			for _, x := range s.Lhs {
				b.bind(x)
			}
			return b.unsupported(stmt, from, "compound assignments are outside the subset")
		}
		for _, x := range s.Rhs {
			b.bind(x)
		}
		for _, x := range s.Lhs {
			if id, ok := x.(*ast.Ident); ok && s.Tok == token.DEFINE {
				scope := b.scopes[len(b.scopes)-1]
				if slot, exists := scope.names[id.Name]; exists {
					b.f.bindings[id] = slot
				} else {
					b.declare(id)
				}
			} else {
				b.bind(x)
			}
		}
		return b.one(assignOp, s, from)
	case *ast.DeclStmt:
		decl, ok := s.Decl.(*ast.GenDecl)
		if !ok || decl.Tok != token.VAR {
			return b.unsupported(stmt, from, "only local var declarations are modeled")
		}
		for _, spec := range decl.Specs {
			v := spec.(*ast.ValueSpec)
			b.bind(v.Type)
			for _, x := range v.Values {
				b.bind(x)
			}
			for _, id := range v.Names {
				b.declare(id)
			}
		}
		return b.one(declOp, s, from)
	case *ast.ExprStmt:
		b.bind(s.X)
		return b.one(exprOp, s, from)
	case *ast.IncDecStmt:
		b.bind(s.X)
		return b.one(exprOp, s, from)
	case *ast.DeferStmt:
		b.bind(s.Call)
		return b.one(deferOp, s, from)
	case *ast.IfStmt:
		b.push()
		if s.Init != nil {
			from = b.statement(s.Init, from)
		}
		yes, no := b.branch(s.Cond, s.If, from)
		out := b.braced(s.Body, []int{yes})
		if s.Else == nil {
			out = append(out, no)
		} else {
			out = append(out, b.statement(s.Else, []int{no})...)
		}
		return b.pop(out, s.End())
	case *ast.ForStmt:
		b.push()
		if s.Init != nil {
			from = b.statement(s.Init, from)
		}
		head := b.add(nop, nil, s.For)
		b.connect(from, head)
		yes, no := b.branch(s.Cond, s.For, []int{head})
		post := b.add(nop, nil, s.Body.Rbrace)
		b.loops = append(b.loops, loopTarget{depth: len(b.scopes), end: no, post: post})
		b.connect(b.braced(s.Body, []int{yes}), post)
		b.loops = b.loops[:len(b.loops)-1]
		after := []int{post}
		if s.Post != nil {
			after = b.statement(s.Post, after)
		}
		b.connect(after, head)
		return b.pop([]int{no}, s.End())
	case *ast.BranchStmt:
		if s.Label != nil || len(b.loops) == 0 || (s.Tok != token.BREAK && s.Tok != token.CONTINUE) {
			return b.unsupported(stmt, from, "only unlabeled break and continue in a for loop are modeled")
		}
		loop := b.loops[len(b.loops)-1]
		from = b.clear(b.one(nop, s, from), loop.depth, s.Pos())
		to := loop.end
		if s.Tok == token.CONTINUE {
			to = loop.post
		}
		b.connect(from, to)
		return nil
	case *ast.ReturnStmt:
		for _, x := range s.Results {
			b.bind(x)
		}
		b.one(returnOp, s, from)
		return nil
	default:
		return b.unsupported(stmt, from, fmt.Sprintf("statement %T is outside the subset", stmt))
	}
}

func (b *builder) unsupported(stmt ast.Stmt, from []int, reason string) []int {
	id := b.one(unsupportedOp, stmt, from)[0]
	b.f.nodes[id].reason = reason
	return nil
}

func (b *builder) branch(cond ast.Expr, pos token.Pos, from []int) (int, int) {
	if cond != nil {
		pos = cond.Pos()
		b.bind(cond)
	}
	test := b.add(testOp, cond, pos)
	y, n := b.add(nop, nil, pos), b.add(nop, nil, pos)
	b.f.nodes[test].edges = []edge{{to: y, branch: 1}, {to: n, branch: -1}}
	b.connect(from, test)
	return y, n
}
