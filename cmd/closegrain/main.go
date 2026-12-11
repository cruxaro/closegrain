package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/orivstelq/closegrain"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 1 && args[0] == "version" {
		if _, err := fmt.Fprintln(stdout, "closegrain 0.1.0"); err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
		return 0
	}
	fs := flag.NewFlagSet("closegrain", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: closegrain [options] FILE.go [FILE.go ...]")
		fmt.Fprintln(stderr, "Analyze explicitly selected files from one Go package.")
		fs.PrintDefaults()
	}
	format := fs.String("format", "text", "text or json")
	failOn := fs.String("fail-on", "possible", "possible, definite, or none")
	var options closegrain.Options
	fs.BoolVar(&options.Graphs, "cfg", false, "include control-flow graphs in JSON output")
	fs.IntVar(&options.MaxSteps, "steps", 25000, "abstract transition budget")
	fs.IntVar(&options.MaxStates, "states", 64, "per-node and per-summary state budget")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if (*format != "json" && *format != "text") || (*failOn != "possible" && *failOn != "definite" && *failOn != "none") ||
		(options.Graphs && *format != "json") {
		fmt.Fprintln(stderr, "closegrain: choose a supported format and threshold; -cfg requires -format json")
		return 2
	}
	files, err := sources(fs.Args())
	if err != nil {
		fmt.Fprintln(stderr, "closegrain:", err)
		return 2
	}
	report, err := closegrain.Analyze(ctx, files, options)
	if err != nil {
		fmt.Fprintln(stderr, "closegrain:", err)
		return 2
	}
	if *format == "json" {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		err = enc.Encode(report)
	} else {
		err = textReport(stdout, report)
	}
	if err != nil {
		fmt.Fprintln(stderr, "closegrain:", err)
		return 2
	}
	if !report.Complete {
		return 3
	}
	for _, finding := range report.Diagnostics {
		if *failOn == "possible" || (*failOn == "definite" && finding.Certainty == "definite") {
			return 1
		}
	}
	return 0
}

func sources(paths []string) ([]closegrain.Source, error) {
	if len(paths) < 1 || len(paths) > closegrain.MaxFiles {
		return nil, fmt.Errorf("provide 1..%d source files", closegrain.MaxFiles)
	}
	remaining := closegrain.MaxSourceBytes
	files := make([]closegrain.Source, 0, len(paths))
	for _, path := range paths {
		if filepath.Ext(path) != ".go" {
			return nil, fmt.Errorf("%q does not have a .go extension", path)
		}
		info, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() || info.Size() > int64(remaining) {
			return nil, fmt.Errorf("%q exceeds the remaining input limit or is not a regular file", path)
		}
		file, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(file, int64(remaining)+1))
		closeErr := file.Close()
		if err := errors.Join(err, closeErr); err != nil {
			return nil, err
		}
		if len(data) > remaining {
			return nil, fmt.Errorf("%q exceeds the remaining input limit", path)
		}
		remaining -= len(data)
		files = append(files, closegrain.Source{Name: path, Text: data})
	}
	return files, nil
}

func textReport(w io.Writer, report closegrain.Report) error {
	for _, f := range report.Diagnostics {
		p := f.Location
		if _, err := fmt.Fprintf(w, "%s:%d:%d: %s %s: %s\n", p.File, p.Line, p.Column, f.Certainty, f.Code, f.Message); err != nil {
			return err
		}
		for _, note := range f.Evidence {
			p := note.Location
			if _, err := fmt.Fprintf(w, "  %s:%d:%d: %s\n", p.File, p.Line, p.Column, note.Detail); err != nil {
				return err
			}
		}
	}
	status := "complete within model"
	if !report.Complete {
		status = "incomplete"
	}
	_, err := fmt.Fprintf(w, "%s: %d functions, %d steps, %d summaries, %d diagnostics\n",
		status, report.Functions, report.Steps, report.Summaries, len(report.Diagnostics))
	return err
}
