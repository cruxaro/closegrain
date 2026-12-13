# Closegrain

Closegrain checks how Go functions use and close files. It follows file aliases through branches and local helpers, separates success and failure paths from `os.Open`, and models the receiver captured by `defer f.Close()`. Each finding includes a source location and one route to the operation.

## Install and run

Build with Go 1.25 or later. Closegrain has no third-party dependencies.

Download the [v0.1.0 source archive and SHA-256 manifest](https://github.com/cruxaro/closegrain/releases/tag/v0.1.0)
with access to the private repository. Verify the archive with
`shasum -a 256 -c SHA256SUMS` before extracting it. Run the commands below
from the extracted directory or a source checkout.

```sh
go install ./cmd/closegrain
closegrain testdata/corpus/leak.go
```

The example reports a definite `file-leak` at the acquisition in `leak.go`. Its acquisition succeeds, the error test takes the success branch, and the function returns without closing or returning the handle.

Select Go files that belong to one package and one build configuration. The analyzer uses the files you supply and never runs their code.

```sh
closegrain -format json -cfg first.go second.go > files.json
closegrain -fail-on definite first.go second.go
```

The CLI returns 0 when no finding meets your threshold, 1 when a resource finding meets it, 2 for command or input errors, and 3 when coverage is incomplete. The default threshold includes both definite and possible findings. See [JSON and exit status](docs/report.md) for automation.

## What it follows

- Direct calls to `os.Open`, `os.OpenFile`, `os.Create`, and `os.CreateTemp`, including imports with an alias.
- Calls to `Close` and selected I/O and metadata methods on modeled files. A `Name` call can use a closed file.
- File variables, assignment aliases, simultaneous assignment, explicit return transfer, and captured `defer file.Close()` receivers.
- Structured `if` and `for`, including simple Boolean guards, acquisition error checks, and unlabeled `break` or `continue`.
- Direct nonrecursive calls to named functions supplied in the same package. A summary carries argument ownership effects and returned file values back into its caller.

At a function entry with no analyzed caller, explicit `*os.File` parameters are assumed to be distinct, open, borrowed handles. Seen local callers can supply aliased, nil, or closed file values. An explicit return transfers ownership of a fresh handle; an open handle left behind remains the function's responsibility. A fresh resource discarded before exit remains visible as a cleanup obligation.

Definite findings hold across the modeled visits to an operation and have a witness that does not depend on an opaque branch. A definite leak is conditional on successful acquisition and a modeled exit. Possible findings include cases where only some routes have the defect or a branch's feasibility is unresolved. Numeric predicates, arbitrary types, and external API effects remain outside this abstraction. Interesting source that uses unsupported control flow, recursion, concurrent operations, closures, mutable pointer access, or other defer forms can produce an incomplete result. Inspect the coverage diagnostic as well as any resource findings.

Use the source package API with explicit bytes when embedding the analyzer.

```go
report, err := closegrain.Analyze(ctx, []closegrain.Source{
    {Name: "files.go", Text: source},
}, closegrain.Options{Graphs: true})
```

## Verify

```sh
go test ./...
go test -run TestLabeledCorpus -v
go vet ./...
GOMAXPROCS=1 go test -p=1 -run '^$' -bench BenchmarkCorpus -benchmem -benchtime 20x -count 5
```

The labeled corpus compares exact source lines, rule IDs, function names, and certainty. It includes clean code, actual resource defects, and explicitly unsupported syntax. An independent lifecycle interpreter checks 1,296 short aliasing and deferred-close programs. A separate regression exercises a known false-positive boundary where numeric predicates hide an infeasible route. These examples establish behavior for the tested model. They cannot estimate real-world accuracy. [Implementation design](docs/design.md).
