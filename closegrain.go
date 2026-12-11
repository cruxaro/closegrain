// Package closegrain analyzes file-resource lifetimes in a documented subset of
// Go. It consumes source bytes without loading or executing the target package.
package closegrain

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"sort"
	"strconv"
)

const (
	// MaxFiles and MaxSourceBytes bound a single package analysis.
	MaxFiles       = 32
	MaxSourceBytes = 2 << 20
	maxASTNodes    = 25_000
	maxASTDepth    = 128
	maxFunctions   = 192
	maxVariables   = 128
	maxCFGNodes    = 4096
	maxResources   = 16
	maxOrigins     = 128
	maxDeferred    = 16
	maxCallDepth   = 12
)

// Source supplies one Go source file. Name appears in source-linked reports.
type Source struct {
	Name string
	Text []byte
}

// Options controls the worklist and report size. Zero values use 25,000
// transitions and at most 64 abstract states per CFG node and helper signature.
type Options struct {
	MaxSteps  int
	MaxStates int
	Graphs    bool
}

func (o Options) defaults() (Options, error) {
	if o.MaxSteps == 0 {
		o.MaxSteps = 25_000
	}
	if o.MaxStates == 0 {
		o.MaxStates = 64
	}
	if o.MaxSteps < 1 || o.MaxSteps > 250_000 || o.MaxStates < 1 || o.MaxStates > 128 {
		return Options{}, errors.New("step budget must be 1..250000 and state budget 1..128")
	}
	return o, nil
}

// Location is the physical position in a supplied file. Line and column start
// at one. Offset starts at zero; Go columns count bytes.
type Location struct {
	File   string `json:"file"`
	Line   int    `json:"line"`
	Column int    `json:"column"`
	Offset int    `json:"offset"`
}

// Evidence describes a branch, acquisition, or helper call on one abstract route.
type Evidence struct {
	Location Location `json:"location"`
	Detail   string   `json:"detail"`
}

// Diagnostic describes a resource finding or an incomplete-analysis boundary.
type Diagnostic struct {
	Code      string     `json:"code"`
	Certainty string     `json:"certainty"`
	Function  string     `json:"function"`
	Message   string     `json:"message"`
	Location  Location   `json:"location"`
	Evidence  []Evidence `json:"evidence,omitempty"`
}

// Edge is a control-flow graph edge. Branch is "true" or "false" for a
// conditional edge and omitted for an unconditional edge.
type Edge struct {
	To     int    `json:"to"`
	Branch string `json:"branch,omitempty"`
}

// Node is one source-linked instruction within its function graph.
type Node struct {
	ID       int      `json:"id"`
	Kind     string   `json:"kind"`
	Location Location `json:"location"`
	Edges    []Edge   `json:"edges,omitempty"`
}

// Graph is the lowered control-flow graph for a function.
type Graph struct {
	Function string `json:"function"`
	Entry    int    `json:"entry"`
	Nodes    []Node `json:"nodes"`
}

// Report uses schema "closegrain.report/v1". Complete refers to the modeled
// subset and supplied work budgets. It does not imply whole-program coverage.
type Report struct {
	Schema      string       `json:"schema"`
	Package     string       `json:"package"`
	Complete    bool         `json:"complete"`
	Functions   int          `json:"functions"`
	Steps       int          `json:"steps"`
	Summaries   int          `json:"summaries"`
	Diagnostics []Diagnostic `json:"diagnostics"`
	Graphs      []Graph      `json:"graphs,omitempty"`
}

// Analyze parses the explicitly supplied files for one package and checks the
// selected file-resource operations. Syntax errors and invalid input limits
// are returned as errors. Unsupported reachable operations become diagnostics.
func Analyze(ctx context.Context, files []Source, options Options) (Report, error) {
	options, err := options.defaults()
	if err != nil {
		return Report{}, err
	}
	if len(files) < 1 || len(files) > MaxFiles {
		return Report{}, fmt.Errorf("provide 1..%d Go source files", MaxFiles)
	}
	input := append([]Source(nil), files...)
	sort.Slice(input, func(i, j int) bool { return input[i].Name < input[j].Name })
	fsets := token.NewFileSet()
	e := newEngine(ctx, fsets, options)
	var total, astCount int
	for i, source := range input {
		if err := ctx.Err(); err != nil {
			return Report{}, err
		}
		if source.Name == "" || len(source.Name) > 4096 || (i > 0 && input[i-1].Name == source.Name) {
			return Report{}, errors.New("source names must be nonempty, distinct and no longer than 4096 bytes")
		}
		if len(source.Text) > MaxSourceBytes-total {
			return Report{}, fmt.Errorf("source exceeds %d bytes", MaxSourceBytes)
		}
		total += len(source.Text)
		tree, err := parser.ParseFile(fsets, source.Name, source.Text, parser.SkipObjectResolution)
		if err != nil {
			return Report{}, err
		}
		depth, exceeded := 0, false
		ast.Inspect(tree, func(n ast.Node) bool {
			if n == nil {
				depth--
				return true
			}
			astCount++
			depth++
			if depth > maxASTDepth || astCount > maxASTNodes {
				depth--
				exceeded = true
				return false
			}
			return !exceeded
		})
		if exceeded {
			return Report{}, errors.New("AST node or nesting limit exceeded")
		}
		if e.report.Package == "" {
			e.report.Package = tree.Name.Name
		}
		if e.report.Package != tree.Name.Name {
			return Report{}, errors.New("source files use different package names")
		}
		alias := ""
		for _, spec := range tree.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			if err != nil || path != "os" {
				continue
			}
			alias = "os"
			if spec.Name != nil {
				alias = spec.Name.Name
			}
			if alias == "." {
				e.incomplete("", spec.Pos(), "unsupported", "dot-imported os names fall outside the file operation model")
				alias = ""
			}
		}
		for _, decl := range tree.Decls {
			if general, ok := decl.(*ast.GenDecl); ok {
				for _, spec := range general.Specs {
					switch names := spec.(type) {
					case *ast.TypeSpec:
						e.globalName(names.Name)
					case *ast.ValueSpec:
						for _, id := range names.Names {
							e.globalName(id)
						}
					}
				}
			}
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			e.globalName(fn.Name)
			if fn.Recv != nil || fn.Body == nil || fn.Type.TypeParams != nil || fn.Name.Name == "init" {
				e.incomplete(fn.Name.Name, fn.Pos(), "unsupported", "method, generic function, init, or bodyless declaration falls outside this model")
				continue
			}
			if _, exists := e.funcs[fn.Name.Name]; exists {
				return Report{}, fmt.Errorf("duplicate function %s", fn.Name.Name)
			}
			if len(e.order) == maxFunctions {
				return Report{}, errors.New("function count limit exceeded")
			}
			f := lower(fn, alias)
			if f.variables > maxVariables || len(f.params)+len(f.results) > maxVariables || len(f.nodes) > maxCFGNodes {
				e.incomplete(f.name, fn.Pos(), "limit", "function exceeds the CFG node or variable limit")
				continue
			}
			e.funcs[f.name] = f
			e.order = append(e.order, f)
		}
	}
	e.report.Functions = len(e.order)
	for _, f := range e.order {
		if options.Graphs {
			e.report.Graphs = append(e.report.Graphs, f.graph(e.location))
		}
		if e.stopped {
			continue
		}
		args := rootArguments(f)
		if len(args.files) > maxResources {
			e.incomplete(f.name, f.nodes[f.entry].pos, "limit", "entry has too many independent file parameters")
			continue
		}
		e.run(f, args, nil, 0)
	}
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	return e.finish(), nil
}

func (e *engine) globalName(id *ast.Ident) {
	e.packageNames[id.Name] = true
	switch id.Name {
	case "true", "false", "nil", "error", "bool":
		e.incomplete("", id.Pos(), "unsupported", "package shadows a predeclared model name: "+id.Name)
	}
}
