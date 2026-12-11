# Input and execution boundaries

Closegrain treats user-selected Go source as data. It does not typecheck packages, discover a module, load imports, run target commands, evaluate initialization, or write to the input. A project that wants build-tag or platform accuracy should pass the source file set selected for that configuration. The CLI reads regular local .go files up to its package size limit. Reports may contain input paths and source locations.

The library caps input bytes and files, AST nodes and nesting, CFG nodes, variables, expression arity, remembered states, summaries, caller depth, live abstract handles, retained acquisitions, and deferred actions. The default work budget is 25,000 abstract transitions with up to 64 states per node and summary signature. The maximum selectable transition budget is 250,000. Recursion and operations outside the documented semantics cause incomplete diagnostics.

Closegrain's resource model can miss behavior in unsupported code or report possible issues on infeasible paths. It is intended to flag code for inspection. It cannot certify safe runtime behavior of an arbitrary Go program.
