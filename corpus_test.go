package closegrain_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/orivstelq/closegrain"
)

type corpusCase struct {
	File     string
	Complete bool
	Findings []json.RawMessage
}

func readCorpus(t testing.TB) []corpusCase {
	t.Helper()
	raw, err := os.ReadFile("testdata/corpus/expectations.json")
	if err != nil {
		t.Fatal(err)
	}
	var entries []corpusCase
	if err := json.Unmarshal(raw, &entries); err != nil {
		t.Fatal(err)
	}
	return entries
}

func corpusSource(t testing.TB, file string) closegrain.Source {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata/corpus", file))
	if err != nil {
		t.Fatal(err)
	}
	return closegrain.Source{Name: file, Text: raw}
}

func TestLabeledCorpus(t *testing.T) {
	entries := readCorpus(t)
	var cases, wantTotal, fp, misses, incomplete int
	for _, entry := range entries {
		t.Run(entry.File, func(t *testing.T) {
			source := corpusSource(t, entry.File)
			report, err := closegrain.Analyze(context.Background(), []closegrain.Source{source}, closegrain.Options{Graphs: true})
			if err != nil {
				t.Fatal(err)
			}
			if report.Complete != entry.Complete {
				t.Errorf("complete=%v, want %v, diagnostics %+v", report.Complete, entry.Complete, report.Diagnostics)
			}
			want := make(map[string]bool)
			for _, raw := range entry.Findings {
				var labels []any
				if err := json.Unmarshal(raw, &labels); err != nil || len(labels) != 4 {
					t.Fatalf("bad corpus label %s: %v", raw, err)
				}
				key := findingKey(labels[0].(string), labels[1].(string), labels[2].(string), int(labels[3].(float64)))
				want[key] = true
				wantTotal++
			}
			for _, item := range report.Diagnostics {
				if item.Certainty == "incomplete" {
					incomplete++
					continue
				}
				key := findingKey(item.Function, item.Code, item.Certainty, item.Location.Line)
				if !want[key] {
					fp++
					t.Errorf("unlabeled finding %s, %+v", key, item)
				}
				delete(want, key)
			}
			for missing := range want {
				misses++
				t.Errorf("missed labeled finding %s", missing)
			}
			if report.Complete && (report.Steps == 0 || report.Functions == 0 || len(report.Graphs) != report.Functions) {
				t.Errorf("missing analysis and CFG evidence: %+v", report)
			}
			cases++
		})
	}
	t.Logf("%d cases, %d labeled findings, %d false positives, %d false negatives, %d incomplete diagnostics",
		cases, wantTotal, fp, misses, incomplete)
}

func findingKey(fn, code, certainty string, line int) string {
	return fmt.Sprintf("%s:%d %s %s", fn, line, code, certainty)
}

func TestCrossFileSummaryAndDeterministicCFG(t *testing.T) {
	a := closegrain.Source{Name: "a.go", Text: []byte(`package p
import "os"
func use(f *os.File) {
    finish(f)
    f.Sync()
}
`)}
	b := closegrain.Source{Name: "b.go", Text: []byte(`package p
import "os"
func finish(f *os.File) { f.Close() }
`)}
	options := closegrain.Options{Graphs: true}
	first, err := closegrain.Analyze(context.Background(), []closegrain.Source{b, a}, options)
	if err != nil {
		t.Fatal(err)
	}
	second, err := closegrain.Analyze(context.Background(), []closegrain.Source{a, b}, options)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatal("source order changed analysis")
	}
	if !first.Complete || len(first.Diagnostics) != 1 {
		t.Fatalf("unexpected analysis result: %+v", first)
	}
	result := first.Diagnostics[0]
	if result.Code != "use-after-close" || result.Certainty != "definite" || result.Location.File != "a.go" || result.Location.Line != 5 {
		t.Fatalf("unexpected diagnostic: %+v", result)
	}
	found := false
	for _, p := range result.Evidence {
		if p.Location.File == "b.go" && p.Location.Line == 3 {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing helper-close evidence: %+v", result)
	}
}

func TestExplicitBudgetAndPhysicalSourceLocations(t *testing.T) {
	source := corpusSource(t, "loop.go")
	report, err := closegrain.Analyze(context.Background(), []closegrain.Source{source}, closegrain.Options{MaxSteps: 5})
	if err != nil {
		t.Fatal(err)
	}
	if report.Complete || report.Steps != 5 || len(report.Diagnostics) < 1 || report.Diagnostics[0].Code != "limit" {
		t.Fatalf("analysis budget did not stop work: %+v", report)
	}
	lineDirective := closegrain.Source{Name: "physical.go", Text: []byte(`package p
import "os"
func leak() {
//line elsewhere.go:400
    os.Open("demo")
}
`)}
	report, err = closegrain.Analyze(context.Background(), []closegrain.Source{lineDirective}, closegrain.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Diagnostics) != 1 || report.Diagnostics[0].Location.File != lineDirective.Name || report.Diagnostics[0].Location.Line != 5 {
		t.Fatalf("diagnostic did not preserve physical path: %+v", report)
	}
}

func TestGraphBackEdge(t *testing.T) {
	source := corpusSource(t, "loop.go")
	report, err := closegrain.Analyze(context.Background(), []closegrain.Source{source}, closegrain.Options{Graphs: true})
	if err != nil || !report.Complete || len(report.Graphs) != 1 || report.Steps > 500 {
		t.Fatalf("loop fixed-point analysis: %+v (%v)", report, err)
	}
	graph := report.Graphs[0]
	for _, node := range graph.Nodes {
		for _, edge := range node.Edges {
			if edge.To < node.ID {
				return
			}
		}
	}
	t.Fatal("missing loop back edge")
}

func TestOpaqueNumericPredicateReportsOnlyPossible(t *testing.T) {
	src := closegrain.Source{Name: "numeric.go", Text: []byte(`package p
import "os"
func example(f *os.File, n int) {
    if n > 0 {
        f.Close()
        if n <= 0 { f.Read(nil) }
    }
}

func TestSmallProgramsAgainstLifecycleOracle(t *testing.T) {
	// A straight-line reference interpreter for two initially open borrowed
	// handles. Each action records its source line independently of lowering.
	commands := []string{
		"f.Close()", "g.Read(nil)", "g.Close()", "defer f.Close()", "g = f", "f, g = g, f",
	}
	ctx := context.Background()
	for encoding := 0; encoding < 6*6*6*6; encoding++ {
		lines := []string{"package p", "import \"os\"", "func sample(f, g *os.File) {"}
		expected := make(map[int]string)
		open := [2]bool{true, true}
		f, g := 0, 1
		type deferredClose struct{ id, line int }
		var deferred []deferredClose
		close := func(id, line int) {
			if !open[id] {
				expected[line] = "double-close"
			}
			open[id] = false
		}
		for digits, n := encoding, 0; n < 4; n, digits = n+1, digits/len(commands) {
			action := digits % len(commands)
			line := len(lines) + 1
			lines = append(lines, commands[action])
			switch action {
			case 0:
				close(f, line)
			case 1:
				if !open[g] {
					expected[line] = "use-after-close"
				}
			case 2:
				close(g, line)
			case 3:
				deferred = append(deferred, deferredClose{f, line})
			case 4:
				g = f
			case 5:
				f, g = g, f
			}
		}
		for i := len(deferred) - 1; i >= 0; i-- {
			close(deferred[i].id, deferred[i].line)
		}
		lines = append(lines, "}")
		src := strings.Join(lines, "\n")
		input := []closegrain.Source{{Name: "generated.go", Text: []byte(src)}}
		report, err := closegrain.Analyze(ctx, input, closegrain.Options{})
		if err != nil || !report.Complete {
			t.Fatalf("analyze program %d: %v, %+v\n%s", encoding, err, report, src)
		}
		result := make(map[int]string)
		for _, d := range report.Diagnostics {
			if d.Certainty != "definite" {
				t.Fatalf("unexpected certainty in program %d: %+v", encoding, d)
			}
			result[d.Location.Line] = d.Code
		}
		if !reflect.DeepEqual(result, expected) {
			t.Fatalf("program %d gave %v, expected %v\n%s", encoding, result, expected, src)
		}
	}
}
`)}
	report, err := closegrain.Analyze(context.Background(), []closegrain.Source{src}, closegrain.Options{})
	if err != nil || !report.Complete || len(report.Diagnostics) != 1 {
		t.Fatalf("expected one conservative finding: %+v (%v)", report, err)
	}
	if d := report.Diagnostics[0]; d.Code != "use-after-close" || d.Certainty != "possible" {
		t.Fatalf("numerically infeasible route treated as definite: %+v", d)
	}
}

func BenchmarkCorpus(b *testing.B) {
	entries := readCorpus(b)
	sources := make([]closegrain.Source, len(entries))
	for i, entry := range entries {
		sources[i] = corpusSource(b, entry.File)
	}
	for b.Loop() {
		for _, src := range sources {
			if _, err := closegrain.Analyze(context.Background(), []closegrain.Source{src}, closegrain.Options{}); err != nil {
				b.Fatal(err)
			}
		}
	}
}
