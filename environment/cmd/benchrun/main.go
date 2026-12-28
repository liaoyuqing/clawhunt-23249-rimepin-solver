// Command benchrun times the solver over a list of instances and verifies
// every result with the independent checker.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"rimepin/internal/solve"
	"rimepin/internal/verify"
)

type runEntry struct {
	ID        string `json:"id"`
	Status    string `json:"status"`
	Err       string `json:"err,omitempty"`
	Ns        int64  `json:"ns"`
	RSSKiB    int64  `json:"rss_kib"`
	Conflicts int    `json:"conflicts"`
	Decisions int    `json:"decisions"`
	ProofStep int    `json:"proof_steps"`
	Valid     bool   `json:"valid"`
	VerifyErr string `json:"verify_err,omitempty"`
}

type runOut struct {
	Instances []runEntry `json:"instances"`
	TotalNs   int64      `json:"total_ns"`
}

func rssKiB() int64 {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		return 0
	}
	return int64(ru.Maxrss)
}

func main() {
	out := flag.String("out", "", "results JSON path")
	maxConflicts := flag.Int("max-conflicts", 0, "conflict budget")
	flag.Parse()
	var res runOut
	for _, p := range flag.Args() {
		raw, err := os.ReadFile(p)
		if err != nil {
			fmt.Fprintln(os.Stderr, "read:", err)
			os.Exit(1)
		}
		id := filepath.Base(p)
		// Collect garbage from the previous instance outside the timed region so
		// that each measurement starts from a clean heap.
		runtime.GC()
		start := time.Now()
		r, rerr := solve.Resolve(raw, solve.Options{MaxConflicts: *maxConflicts})
		ns := time.Since(start).Nanoseconds()
		e := runEntry{ID: id, Ns: ns, RSSKiB: rssKiB()}
		if rerr != nil {
			e.Err = rerr.Error()
		} else {
			e.Status = string(r.Status)
			e.Conflicts = r.Conflicts
			e.Decisions = r.Decisions
			e.ProofStep = len(r.Proof)
			if verr := verify.Check(raw, r); verr != nil {
				e.VerifyErr = verr.Error()
			} else {
				e.Valid = true
			}
		}
		res.Instances = append(res.Instances, e)
		res.TotalNs += ns
	}
	b, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stderr, "encode:", err)
		os.Exit(1)
	}
	if *out == "" {
		fmt.Println(string(b))
		return
	}
	if err := os.WriteFile(*out, append(b, '\n'), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "write:", err)
		os.Exit(1)
	}
}
