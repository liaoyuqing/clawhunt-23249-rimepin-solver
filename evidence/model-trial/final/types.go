// Package solve implements the Rimepin package registry dependency solver.
package solve

import "errors"

// Options controls solver behaviour. The zero value is the default configuration.
type Options struct {
	// MaxConflicts bounds the amount of conflict work the solver may spend on one
	// instance. Zero means no bound. When the bound is exceeded Resolve returns an
	// error wrapping ErrBudgetExceeded and never reports UNSAT for an unfinished search.
	MaxConflicts int
}

// Status is the decision returned for a satisfiable instance.
type Status string

const (
	StatusSAT   Status = "SAT"
	StatusUNSAT Status = "UNSAT"
)

// ProofStep is one resolution step. A and B are parent clauses, Pivot is the
// variable name "package@version" eliminated by the step, and Conclusion is the
// resolvent. Clauses are sets of literals written as "package@version" (the
// version is selected) or "!package@version" (the version is not selected).
type ProofStep struct {
	A          []string `json:"a"`
	B          []string `json:"b"`
	Pivot      string   `json:"pivot"`
	Conclusion []string `json:"conclusion"`
}

// Result is the outcome of Resolve.
type Result struct {
	Status     Status            `json:"status"`
	Assignment map[string]string `json:"assignment,omitempty"`
	Conflicts  int               `json:"conflicts"`
	Decisions  int               `json:"decisions"`
	Proof      []ProofStep       `json:"proof,omitempty"`
}

// Sentinel errors returned (wrapped) by Resolve.
var (
	ErrInvalidJSON    = errors.New("rimepin: invalid json")
	ErrInvalidInput   = errors.New("rimepin: invalid input")
	ErrUnknownPackage = errors.New("rimepin: unknown package")
	ErrLimitExceeded  = errors.New("rimepin: limit exceeded")
	ErrBudgetExceeded = errors.New("rimepin: conflict budget exceeded")
)
