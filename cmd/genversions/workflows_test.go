package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// A workflow this repo cannot parse is a workflow the forge cannot run: it dies
// in zero seconds with no log, and the only symptom is "Workflow was not
// executed". That happened live 2026-08-16 — a heredoc inside a `run: |` block,
// whose body must start at column 0, silently ended the YAML block scalar; the
// forge answered "could not find expected ':'". Two dispatches were spent on it.
//
// Go's stdlib has no YAML parser and this repo takes no dependencies, so this
// checks the one structural rule that broke, and the only one these files need:
// below `jobs:`, every line belongs to some job, so nothing may sit at column 0.
// A heredoc body, its terminator, and an awk pattern all violate exactly that.
var topLevelKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]*:`)

func TestWorkflowsHaveNothingAtColumnZeroBelowJobs(t *testing.T) {
	dir := filepath.Join("..", "..", ".forgejo", "workflows")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read workflows: %v", err)
	}
	seen := 0
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		seen++
		path := filepath.Join(dir, e.Name())
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		inJobs := false
		for i, line := range strings.Split(string(raw), "\n") {
			if line == "jobs:" {
				inJobs = true
				continue
			}
			if !inJobs || strings.TrimSpace(line) == "" || strings.HasPrefix(line, " ") || strings.HasPrefix(line, "#") {
				continue
			}
			if !topLevelKey.MatchString(line) {
				t.Errorf("%s:%d: %q sits at column 0 below jobs: — it ends the YAML block scalar it appears in, and the forge cannot parse the file",
					e.Name(), i+1, line)
			}
		}
	}
	if seen == 0 {
		t.Fatal("no workflows found — the guard would pass vacuously")
	}
}
