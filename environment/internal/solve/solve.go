package solve

import (
	"fmt"
	"sort"
)

// Resolve solves one registry instance.
//
// The implementation in this file is the deliberately naive starter: it walks
// candidate versions in descending order, rescans every input clause at every
// search node, keeps assignments in a plain table, and returns a resolution
// refutation for UNSAT. It is correct but slow; the reference solution replaces
// the search with clause learning and watched literals.
func Resolve(raw []byte, opt Options) (*Result, error) {
	if opt.MaxConflicts < 0 {
		return nil, fmt.Errorf("%w: negative conflict budget", ErrInvalidInput)
	}
	inst, err := parseInstance(raw)
	if err != nil {
		return nil, err
	}
	s := &naiveSolver{
		inst:   inst,
		opt:    opt,
		assign: make([]int8, inst.numVars()),
	}
	return s.run()
}

type naiveSolver struct {
	inst          *instance
	opt           Options
	assign        []int8
	decisions     []lit32
	conflicts     int
	decisionsMade int
	budgetHit     bool
	proof         []ProofStep
}

func (s *naiveSolver) litValue(l lit32) int8 {
	a := s.assign[varOf(l)]
	if a == 0 {
		return 0
	}
	if litIsNeg(l) {
		return -a
	}
	return a
}

// clauseState returns whether the clause is already satisfied or is falsified
// by the current assignment.
func (s *naiveSolver) clauseState(c []lit32) (satisfied, falsified bool) {
	falsified = true
	for _, l := range c {
		switch s.litValue(l) {
		case 1:
			return true, false
		case 0:
			falsified = false
		}
	}
	return false, falsified
}

func (s *naiveSolver) run() (*Result, error) {
	clause, sat := s.search()
	if s.budgetHit {
		return nil, fmt.Errorf("%w: budget of %d conflicts exceeded", ErrBudgetExceeded, s.opt.MaxConflicts)
	}
	if sat {
		asn := make(map[string]string)
		for v, a := range s.assign {
			if a == 1 {
				pi := s.inst.varPkg[v]
				vi := s.inst.varVer[v]
				asn[s.inst.pkgs[pi].name] = s.inst.pkgs[pi].versions[vi].text
			}
		}
		return &Result{
			Status:     StatusSAT,
			Assignment: asn,
			Conflicts:  s.conflicts,
			Decisions:  s.decisionsMade,
		}, nil
	}
	if len(clause) != 0 {
		return nil, fmt.Errorf("rimepin internal error: root refutation is not empty")
	}
	return &Result{
		Status:    StatusUNSAT,
		Conflicts: s.conflicts,
		Decisions: s.decisionsMade,
		Proof:     s.proof,
	}, nil
}

func (s *naiveSolver) pkgHasVersion(pkg int) bool {
	first := s.inst.firstVar[pkg]
	for vi := 0; vi < len(s.inst.pkgs[pkg].versions); vi++ {
		if s.assign[first+vi] == 1 {
			return true
		}
	}
	return false
}

func (s *naiveSolver) readyClause(pkg int, negative lit32) []lit32 {
	out := make([]lit32, 0, 4)
	if negative >= 0 {
		out = append(out, negative)
	}
	return out
}

// requirement returns the clause that forces pkg to receive a version:
// the first root requirement on pkg, or the first dependency on pkg coming from
// an already selected version. The positive literals are that clause's candidate
// versions.
func (s *naiveSolver) requirement(pkg int) ([]lit32, bool) {
	if ri := s.inst.pkgRoot[pkg]; ri >= 0 {
		r := s.inst.root[ri]
		out := s.readyClause(pkg, -1)
		for _, vi := range r.matches {
			out = append(out, mkLit(s.inst.varOf(pkg, vi), false))
		}
		return out, true
	}
	for _, a := range s.decisions {
		v := varOf(a)
		pi := s.inst.varPkg[v]
		vi := s.inst.varVer[v]
		for _, d := range s.inst.pkgs[pi].versions[vi].deps {
			if d.target != pkg {
				continue
			}
			out := s.readyClause(pkg, negLit(a))
			for _, wi := range d.matches {
				out = append(out, mkLit(s.inst.varOf(pkg, wi), false))
			}
			return out, true
		}
	}
	return nil, false
}

// selectedVersion returns the index of the version currently selected for pkg,
// or -1 when the package has no selected version.
func (s *naiveSolver) selectedVersion(pkg int) int {
	first := s.inst.firstVar[pkg]
	for vi := 0; vi < len(s.inst.pkgs[pkg].versions); vi++ {
		if s.assign[first+vi] == 1 {
			return vi
		}
	}
	return -1
}

// falsifiedIfAbsent reports whether a clause is false under the reading in
// which every still-unassigned version is simply not installed: a positive
// literal is then false and a negative literal is true.
func (s *naiveSolver) falsifiedIfAbsent(c []lit32) bool {
	for _, l := range c {
		a := s.assign[varOf(l)]
		if a == 0 {
			if litIsNeg(l) {
				return false
			}
			continue
		}
		if !litIsNeg(l) {
			return false
		}
	}
	return true
}

// deriveImplicitConflict resolves a clause that is falsified under the
// "absent means not installed" reading with the at-most-one clauses of the
// packages it mentions. Every unassigned literal disappears; the result is a
// clause over selected versions that is false under the current decisions.
func (s *naiveSolver) deriveImplicitConflict(c []lit32) []lit32 {
	cur := append([]lit32(nil), c...)
	for _, l := range cur {
		v := varOf(l)
		if s.assign[v] != 0 {
			continue
		}
		pkg := s.inst.varPkg[v]
		sel := s.selectedVersion(pkg)
		if sel < 0 {
			continue
		}
		mutex := []lit32{mkLit(s.inst.varOf(pkg, sel), true), mkLit(v, true)}
		next := resolveOn(cur, mutex, v)
		s.recordResolution(cur, mutex, v, next)
		cur = next
	}
	return cur
}

func (s *naiveSolver) recordResolution(a, b []lit32, pivotVar int, out []lit32) {
	s.proof = append(s.proof, ProofStep{
		A:          s.inst.clauseNames(a),
		B:          s.inst.clauseNames(b),
		Pivot:      s.inst.varName[pivotVar],
		Conclusion: s.inst.clauseNames(out),
	})
}

func containsLit(c []lit32, l lit32) bool {
	for _, x := range c {
		if x == l {
			return true
		}
	}
	return false
}

// search returns either a satisfying assignment (sat == true) or a clause that
// is falsified by the current decisions and is derivable by resolution from
// input clauses (sat == false).
func (s *naiveSolver) search() ([]lit32, bool) {
	for _, c := range s.inst.clauses {
		sat, falsified := s.clauseState(c)
		if sat || !falsified {
			continue
		}
		s.conflicts++
		if s.opt.MaxConflicts > 0 && s.conflicts > s.opt.MaxConflicts {
			s.budgetHit = true
			return nil, false
		}
		return c, false
	}

	pkg := -1
	var req []lit32
	for p := 0; p < len(s.inst.pkgs); p++ {
		if s.pkgHasVersion(p) {
			continue
		}
		if r, ok := s.requirement(p); ok {
			pkg = p
			req = r
			break
		}
	}
	if pkg < 0 {
		// Every required package has a version. Unselected versions are read as
		// "not installed", so a clause can now be falsified even though none of
		// its unassigned literals was explicitly set to false. Such a clause is
		// a real conflict: derive a refutation over the selected versions by
		// resolving with the at-most-one clauses, then treat it like any other
		// conflict so the search backtracks instead of reporting a bad model.
		for _, c := range s.inst.clauses {
			if !s.falsifiedIfAbsent(c) {
				continue
			}
			s.conflicts++
			if s.opt.MaxConflicts > 0 && s.conflicts > s.opt.MaxConflicts {
				s.budgetHit = true
				return nil, false
			}
			return s.deriveImplicitConflict(c), false
		}
		return nil, true
	}

	cands := make([]lit32, 0, len(req))
	for _, l := range req {
		if !litIsNeg(l) {
			cands = append(cands, l)
		}
	}
	sort.SliceStable(cands, func(i, j int) bool {
		vi := s.inst.varVer[varOf(cands[i])]
		vj := s.inst.varVer[varOf(cands[j])]
		return s.inst.pkgs[pkg].versions[vj].num.less(s.inst.pkgs[pkg].versions[vi].num)
	})

	branches := make([][]lit32, 0, len(cands))
	for _, l := range cands {
		v := varOf(l)
		s.assign[v] = 1
		s.decisions = append(s.decisions, l)
		s.decisionsMade++
		refutation, sat := s.search()
		if s.budgetHit {
			s.assign[v] = 0
			s.decisions = s.decisions[:len(s.decisions)-1]
			return nil, false
		}
		if sat {
			return nil, true
		}
		s.assign[v] = 0
		s.decisions = s.decisions[:len(s.decisions)-1]
		if !containsLit(refutation, negLit(l)) {
			return refutation, false
		}
		branches = append(branches, refutation)
	}

	cur := append([]lit32(nil), req...)
	for i, l := range cands {
		pivotVar := varOf(l)
		next := resolveOn(cur, branches[i], pivotVar)
		s.recordResolution(cur, branches[i], pivotVar, next)
		cur = next
	}
	return cur, false
}
