package closegrain_test

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/orivstelq/closegrain"
)

func TestSmallProgramsAgainstLifecycleOracle(t *testing.T) {
	// A straight-line reference interpreter for two initially open borrowed
	// handles. Each action records its source line independently of lowering.
	commands := []string{
		"f.Close()", "g.Read(nil)", "g.Close()", "defer f.Close()", "g = f", "f, g = g, f",
	}
	ctx := context.Background()
	const length = 4
	programs := 1
	for range length {
		programs *= len(commands)
	}
	for encoding := 0; encoding < programs; encoding++ {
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
		for digits, n := encoding, 0; n < length; n, digits = n+1, digits/len(commands) {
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
			if _, duplicate := result[d.Location.Line]; duplicate {
				t.Fatalf("duplicate diagnostic in program %d at line %d", encoding, d.Location.Line)
			}
			result[d.Location.Line] = d.Code
		}
		if !reflect.DeepEqual(result, expected) {
			t.Fatalf("program %d gave %v, expected %v\n%s", encoding, result, expected, src)
		}
	}
}
