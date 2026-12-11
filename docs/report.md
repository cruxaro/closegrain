# Machine-readable reports

Run `closegrain -format json file.go` to emit one `closegrain.report/v1` object. Add `-cfg` to include source-linked control-flow graphs. No target dependency resolution is needed.

The top-level fields are `schema`, `package`, `complete`, `functions`, `steps`, `summaries`, and `diagnostics`. Optional `graphs` entries have a function name, an entry node ID, and a list of nodes with outgoing edges. Node IDs are local to the graph. Branch edges carry the string `true` or `false`.

Diagnostic fields are `code`, `certainty`, `function`, `message`, `location` and optional `evidence`. `location` uses the supplied input filename, one-based line and byte column, and zero-based byte offset. It ignores Go line directives. Evidence is one bounded model route with explanatory source positions. It may include a helper's close site or the exiting function's return. Treat unexplained branch conditions on that route as feasibility checks.

| Code | Meaning |
| --- | --- |
| `file-leak` | A locally owned successful acquisition can remain open at a modeled exit. |
| `use-after-close` | A modeled operation requiring an open file sees a closed handle. |
| `double-close` | A Close runs on an already closed handle. |
| `nil-file` | A modeled file operation runs without a successfully acquired file. |
| `unsupported` | The model cannot continue a reachable operation, call or declaration. |
| `limit` | The analyzer exhausted a declared work bound. |

Resource findings have `definite` or `possible` certainty. Coverage findings have `incomplete` certainty. If `complete` is false, remaining resource findings are conservatively classified as possible.

| Exit | Meaning |
| --- | --- |
| 0 | The command ran and the selected threshold found no reportable resource issue. |
| 1 | At least one resource issue met the configured threshold. |
| 2 | Command, read, parse, package, cancellation or output error. |
| 3 | The bounded model marked one or more analysis paths incomplete. |

Exit 3 overrides the finding threshold. `-fail-on none` writes findings without returning 1.
