package solve

import "fmt"

// Resolve solves one registry instance.
//
// The reference solution keeps the public entry point and the parsing/validation
// code unchanged and replaces the naive search with a clause-learning SAT
// engine: watched-literal propagation, first-UIP conflict analysis, non-
// chronological backjumping, VSIDS-style branching, restarts that keep learnt
// clauses, and periodic cleanup of low-quality learnt clauses. Every learned
// clause is produced by explicit resolution steps, so an UNSAT result carries a
// refutation that an independent checker can replay.
func Resolve(raw []byte, opt Options) (*Result, error) {
	if opt.MaxConflicts < 0 {
		return nil, fmt.Errorf("%w: negative conflict budget", ErrInvalidInput)
	}
	inst, err := parseInstance(raw)
	if err != nil {
		return nil, err
	}
	s := newCDCL(inst, opt)
	return s.run()
}
