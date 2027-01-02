// curator-compat is a development-only command. Run from the repository root.
package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/KRDucky/curator/internal/compatcheck"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) < 2 {
		return fmt.Errorf("usage: curator-compat fingerprints|plan|decision-plan|decision-evaluate|compare-decisions CAPTURE [ALLOWLIST]|compare BASELINE [ALLOWLIST]")
	}
	snapshots, err := compatcheck.Load("testdata/compat")
	if err != nil {
		return err
	}
	var data any
	switch os.Args[1] {
	case "fingerprints":
		data, err = compatcheck.Fingerprints(snapshots)
	case "plan":
		p, e := compatcheck.BuildPlan("testdata/parser", snapshots)
		if e != nil {
			return e
		}
		digest, e := compatcheck.PlanDigest(p)
		if e != nil {
			return e
		}
		data = struct {
			compatcheck.Plan
			Digest string `json:"plan_digest"`
		}{p, digest}
	case "decision-plan", "decision-evaluate":
		m, e := compatcheck.BuildDecisionMatrix(snapshots)
		if e != nil {
			return e
		}
		if os.Args[1] == "decision-plan" {
			data = m
		} else {
			results := map[string]any{}
			for _, c := range m.Cases {
				d, e := m.Evaluate(c)
				if e != nil {
					return fmt.Errorf("%s: %w", c.ID, e)
				}
				results[c.ID] = d
			}
			data = results
		}
	case "compare-decisions":
		if len(os.Args) < 3 || len(os.Args) > 4 {
			return fmt.Errorf("compare-decisions requires CAPTURE [ALLOWLIST]")
		}
		m, e := compatcheck.BuildDecisionMatrix(snapshots)
		if e != nil {
			return e
		}
		var baseline compatcheck.Baseline
		if e := compatcheck.ReadJSON("testdata/compat/upstream-capture.json", &baseline); e != nil {
			return e
		}
		var actual compatcheck.DecisionCapture
		if e := compatcheck.ReadJSON(os.Args[2], &actual); e != nil {
			return e
		}
		diffs, e := compatcheck.CompareDecisions(m, actual, baseline.Apps)
		if e != nil {
			return e
		}
		var allow []compatcheck.Difference
		if len(os.Args) == 4 {
			if e := compatcheck.ReadJSON(os.Args[3], &allow); e != nil {
				return e
			}
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if e := enc.Encode(diffs); e != nil {
			return e
		}
		return compatcheck.CheckDifferences(diffs, allow)
	case "compare":
		if len(os.Args) < 3 || len(os.Args) > 4 {
			return fmt.Errorf("compare requires BASELINE [ALLOWLIST]")
		}
		p, e := compatcheck.BuildPlan("testdata/parser", snapshots)
		if e != nil {
			return e
		}
		var b compatcheck.Baseline
		if e := compatcheck.ReadJSON(os.Args[2], &b); e != nil {
			return e
		}
		if e := b.Validate(p); e != nil {
			return e
		}
		diffs, e := compatcheck.Differences(p, b, compatcheck.Evaluate(p, b.CapturedAt, false))
		if e != nil {
			return e
		}
		var allow []compatcheck.Difference
		if len(os.Args) == 4 {
			if e := compatcheck.ReadJSON(os.Args[3], &allow); e != nil {
				return e
			}
		}
		if e := json.NewEncoder(os.Stdout).Encode(diffs); e != nil {
			return e
		}
		return compatcheck.CheckDifferences(diffs, allow)
	default:
		return fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		return err
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(data)
}
