package closegrain

import (
	"context"
	"fmt"
	"go/ast"
	"go/token"
	"slices"
	"sort"
)

type diagnosticKey struct {
	fn   string
	pos  token.Pos
	code string
}

type observation struct {
	good, bad bool
	witness   bool
	diag      Diagnostic
}

type engine struct {
	context      context.Context
	positions    *token.FileSet
	options      Options
	funcs        map[string]*function
	packageNames map[string]bool
	order        []*function
	active       map[string]bool
	cache        map[string][]outcome
	seen         map[diagnosticKey]*observation
	report       Report
	stopped      bool
	remembered   int
}

func newEngine(ctx context.Context, positions *token.FileSet, options Options) *engine {
	return &engine{
		context: ctx, positions: positions, options: options,
		funcs: make(map[string]*function), packageNames: make(map[string]bool), active: make(map[string]bool),
		cache: make(map[string][]outcome), seen: make(map[diagnosticKey]*observation),
		report: Report{Schema: "closegrain.report/v1", Complete: true, Diagnostics: []Diagnostic{}},
	}
}

func (e *engine) location(pos token.Pos) Location {
	p := e.positions.PositionFor(pos, false)
	return Location{File: p.Filename, Line: p.Line, Column: p.Column, Offset: p.Offset}
}

func (e *engine) incomplete(fn string, pos token.Pos, code, reason string) {
	e.report.Complete = false
	key := diagnosticKey{fn, pos, code}
	if _, ok := e.seen[key]; !ok {
		e.seen[key] = &observation{bad: true, diag: Diagnostic{
			Code: code, Certainty: "incomplete", Function: fn, Location: e.location(pos), Message: reason,
		}}
	}
}

func (e *engine) observe(fn string, pos token.Pos, code string, bad bool, message string, s state, extra ...point) {
	key := diagnosticKey{fn, pos, code}
	o := e.seen[key]
	if o == nil {
		o = &observation{}
		e.seen[key] = o
	}
	if !bad {
		o.good = true
		return
	}
	if o.bad && (o.witness || s.speculative) {
		return
	}
	o.bad, o.witness = true, !s.speculative
	o.diag = Diagnostic{Code: code, Function: fn, Location: e.location(pos), Message: message}
	for _, list := range [][]point{s.trace, extra} {
		for _, event := range list {
			if event.pos.IsValid() {
				o.diag.Evidence = append(o.diag.Evidence, Evidence{e.location(event.pos), event.detail})
			}
		}
	}
}

func (e *engine) finish() Report {
	for _, o := range e.seen {
		if !o.bad {
			continue
		}
		d := o.diag
		if d.Certainty == "" {
			d.Certainty = "definite"
			if o.good || !o.witness || !e.report.Complete {
				d.Certainty = "possible"
			}
		}
		e.report.Diagnostics = append(e.report.Diagnostics, d)
	}
	sort.Slice(e.report.Diagnostics, func(i, j int) bool {
		a, b := e.report.Diagnostics[i], e.report.Diagnostics[j]
		if a.Location.File != b.Location.File {
			return a.Location.File < b.Location.File
		}
		if a.Location.Offset != b.Location.Offset {
			return a.Location.Offset < b.Location.Offset
		}
		if a.Code != b.Code {
			return a.Code < b.Code
		}
		return a.Function < b.Function
	})
	return e.report
}

type task struct {
	id int
	s  state
}

type invocation struct {
	e     *engine
	f     *function
	depth int
}

func (e *engine) run(f *function, args summaryInput, route []point, depth int) []outcome {
	key := f.name + "\x00" + string(appendResources(appendValues([]byte{truthBit(args.speculative)}, args.params), args.files))
	if found, ok := e.cache[key]; ok {
		return found
	}
	if e.report.Summaries >= 512 {
		e.incomplete(f.name, f.nodes[f.entry].pos, "limit", "summary cache budget reached")
		return nil
	}
	v := invocation{e, f, depth}
	e.report.Summaries++
	e.active[f.name] = true
	defer delete(e.active, f.name)
	initial := state{
		locals: make([]value, f.variables), params: slices.Clone(args.params),
		files: slices.Clone(args.files), trace: slices.Clone(route),
		speculative: args.speculative,
	}
	for i, p := range f.params {
		if p.slot >= 0 {
			initial.locals[p.slot] = args.params[i]
		}
	}
	for _, p := range f.results {
		if p.slot >= 0 {
			initial.locals[p.slot] = p.zero
		}
	}
	known := make([]map[string]bool, len(f.nodes))
	var remembered int
	defer func() { e.remembered -= remembered }()
	frontier := make([]task, 0, 32)
	push := func(id int, s state) {
		if len(s.born) > maxOrigins {
			e.incomplete(f.name, f.nodes[id].pos, "limit", "retained acquisition origin limit reached")
			return
		}
		s = s.clone()
		s.normalize()
		key := s.key()
		if known[id] == nil {
			known[id] = make(map[string]bool)
		}
		if known[id][key] {
			return
		}
		if len(known[id]) >= e.options.MaxStates {
			e.incomplete(f.name, f.nodes[id].pos, "limit", "distinct state budget reached at this CFG node")
			return
		}
		if e.remembered >= 16_384 {
			e.incomplete(f.name, f.nodes[id].pos, "limit", "live worklist state budget reached")
			return
		}
		known[id][key] = true
		e.remembered++
		remembered++
		frontier = append(frontier, task{id, s})
	}
	push(f.entry, initial)
	outcomes := make([]outcome, 0, 4)
	outKeys := make(map[string]bool)
	for cursor := 0; cursor < len(frontier); cursor++ {
		if e.stopped || e.context.Err() != nil {
			break
		}
		current := frontier[cursor]
		frontier[cursor] = task{}
		n := f.nodes[current.id]
		if !v.consume(n.pos) {
			break
		}
		next := func(s state) {
			for _, to := range n.edges {
				push(to.to, s)
			}
		}
		switch n.op {
		case nop:
			next(current.s)
		case clearOp:
			for _, slot := range n.locals {
				current.s.locals[slot] = value{}
			}
			next(current.s)
		case unsupportedOp:
			e.incomplete(f.name, n.pos, "unsupported", n.reason)
		case testOp:
			cond, _ := n.node.(ast.Expr)
			rows := []evaluation{{s: current.s, values: []value{{kind: vTrue}}}}
			if cond != nil {
				rows = v.eval(current.s, cond, 1)
			}
			for _, row := range rows {
				t := row.values[0].kind
				for _, to := range n.edges {
					if (t == vTrue && to.branch == -1) || (t == vFalse && to.branch == 1) {
						continue
					}
					s := row.s
					branch := "condition takes the true edge"
					if to.branch == -1 {
						branch = "condition takes the false edge"
					}
					if t == vUnknown {
						s = s.clone()
						s.speculative = true
						v.refineBool(&s, cond, to.branch == 1)
					}
					s.note(n.pos, branch)
					push(to.to, s)
				}
			}
		case returnOp:
			for _, out := range v.exit(current.s, n) {
				key := string(appendResources(appendValues([]byte{truthBit(out.speculative)}, out.values), out.files))
				if outKeys[key] {
					continue
				}
				if len(outcomes) >= e.options.MaxStates {
					e.incomplete(f.name, n.pos, "limit", "distinct summary result budget reached")
					break
				}
				outKeys[key] = true
				outcomes = append(outcomes, out)
			}
		default:
			for _, s := range v.execute(current.s, n) {
				next(s)
			}
		}
	}
	e.cache[key] = outcomes
	return outcomes
}

func (v invocation) consume(pos token.Pos) bool {
	if v.e.stopped || v.e.context.Err() != nil {
		return false
	}
	if v.e.report.Steps >= v.e.options.MaxSteps {
		v.e.stopped = true
		v.e.incomplete(v.f.name, pos, "limit", "total abstract transition budget reached")
		return false
	}
	v.e.report.Steps++
	return true
}

func (v invocation) exit(s state, n instruction) []outcome {
	var rows []evaluation
	if stmt, ok := n.node.(*ast.ReturnStmt); ok && len(stmt.Results) > 0 {
		rows = v.evalList(s, stmt.Results, len(v.f.results), n.pos)
	} else {
		values := make([]value, len(v.f.results))
		for i, result := range v.f.results {
			if result.slot >= 0 {
				values[i] = s.locals[result.slot]
			}
		}
		rows = []evaluation{{s: s, values: values}}
	}
	var exits []outcome
	for _, row := range rows {
		s := row.s.clone()
		for i := len(s.defers) - 1; i >= 0; i-- {
			p := s.defers[i]
			v.fileOp(&s, p.handle, p.pos, "Close")
		}
		returned := make(map[int]bool)
		for _, val := range row.values {
			if val.kind == vHandle {
				returned[val.id] = true
			}
		}
		for _, origin := range s.born {
			leak := slices.Contains(s.lost, origin)
			for i, file := range s.files {
				if file.owned && file.open && file.origin == origin && !returned[i+1] {
					leak = true
				}
			}
			v.e.observe(v.f.name, origin, "file-leak", leak, "an owned file is still open at a modeled function exit",
				s, point{n.pos, fmt.Sprintf("%s returns without closing or transferring this handle", v.f.name)})
		}
		exits = append(exits, s.outcome(row.values))
	}
	return exits
}
