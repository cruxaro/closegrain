package main

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/orivstelq/closegrain"
)

func TestCLIReportsFindingsAndIncompleteAnalysis(t *testing.T) {
	cases := []struct {
		file   string
		flags  []string
		exit   int
		report bool
	}{
		{"leak.go", nil, 1, true},
		{"safe.go", nil, 0, true},
		{"branch.go", []string{"-fail-on", "definite"}, 0, true},
		{"unsupported.go", []string{"-fail-on", "none"}, 3, true},
		{"missing.go", nil, 2, false},
	}
	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			file := filepath.Join("..", "..", "testdata", "corpus", tc.file)
			args := append(append([]string{"-format", "json", "-cfg"}, tc.flags...), file)
			if code := run(context.Background(), args, &stdout, &stderr); code != tc.exit {
				t.Fatalf("exit %d, want %d: %s\n%s", code, tc.exit, stdout.String(), stderr.String())
			}
			if tc.report {
				var report closegrain.Report
				if err := json.Unmarshal(stdout.Bytes(), &report); err != nil || len(report.Graphs) == 0 {
					t.Fatalf("missing structured report: %s (%v)", stdout.String(), err)
				}
			}
		})
	}
}
