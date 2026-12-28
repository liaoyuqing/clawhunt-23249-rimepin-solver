// Command rimepin solves one registry document and verifies the result.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"rimepin/internal/solve"
	"rimepin/internal/verify"
)

func main() {
	check := flag.Bool("check", true, "verify the result with the independent checker")
	maxConflicts := flag.Int("max-conflicts", 0, "optional conflict budget")
	flag.Parse()
	if flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: rimepin [-check] [-max-conflicts N] <instance.json>")
		os.Exit(2)
	}
	raw, err := os.ReadFile(flag.Arg(0))
	if err != nil {
		fmt.Fprintln(os.Stderr, "read:", err)
		os.Exit(1)
	}
	res, err := solve.Resolve(raw, solve.Options{MaxConflicts: *maxConflicts})
	if err != nil {
		fmt.Fprintln(os.Stderr, "resolve:", err)
		os.Exit(1)
	}
	if *check {
		if err := verify.Check(raw, res); err != nil {
			fmt.Fprintln(os.Stderr, "verify:", err)
			os.Exit(1)
		}
	}
	out := struct {
		Result *solve.Result `json:"result"`
		Proof  int           `json:"proof_steps"`
	}{
		Result: res,
		Proof:  len(res.Proof),
	}
	enc := json.NewEncoder(os.Stdout)
	if err := enc.Encode(out); err != nil {
		fmt.Fprintln(os.Stderr, "encode:", err)
		os.Exit(1)
	}
}
