package solve

import (
	"fmt"
)

// Resolve solves one registry instance.
//
// The search is a small deterministic CDCL solver: clauses from the canonical
// clause set are watched two literals at a time, decisions are guided by a
// VSIDS-style activity order, and every conflict is analysed into a learned
// 1-UIP clause. Whenever a resolution is performed for conflict analysis the
// step is recorded, so a refutation for UNSAT is available without replaying
// the search. Decisions are tried with a saved phase that starts positive,
// which matches the "install a version" reading of the registry semantics.
func Resolve(raw []byte, opt Options) (*Result, error) {
	if opt.MaxConflicts < 0 {
		return nil, fmt.Errorf("%w: negative conflict budget", ErrInvalidInput)
	}
	inst, err := parseInstance(raw)
	if err != nil {
		return nil, err
	}
	s := newCDCLSolver(inst, opt)
	return s.run()
}

type cdclSolver struct {
	inst *instance
	opt  Options

	clauses [][]lit32
	watches [][]int32

	assign   []int8
	level    []int32 // decision level of each variable
	reason   []int32 // clause index that implied the variable, -1 for decisions
	phase    []int8  // saved polarity: 1 positive, -1 negative
	trailPos []int32 // position of the variable on the trail, -1 when unassigned

	activity []float64
	varInc   float64

	seen    []bool
	touched []int

	trail    []lit32
	trailLim []int32
	qhead    int

	conflicts     int
	decisionsMade int
	proof         []ProofStep
}

func newCDCLSolver(inst *instance, opt Options) *cdclSolver {
	n := inst.numVars()
	s := &cdclSolver{
		inst:     inst,
		opt:      opt,
		assign:   make([]int8, n),
		level:    make([]int32, n),
		reason:   make([]int32, n),
		phase:    make([]int8, n),
		trailPos: make([]int32, n),
		activity: make([]float64, n),
		varInc:   1,
		seen:     make([]bool, n),
	}
	for v := range s.reason {
		s.reason[v] = -1
		s.phase[v] = 1
		s.trailPos[v] = -1
	}
	return s
}

func (s *cdclSolver) litValue(l lit32) int8 {
	a := s.assign[varOf(l)]
	if a == 0 {
		return 0
	}
	if litIsNeg(l) {
		return -a
	}
	return a
}

func (s *cdclSolver) curLevel() int {
	return len(s.trailLim)
}

func (s *cdclSolver) enqueue(l lit32, reason int32) bool {
	v := varOf(l)
	if a := s.assign[v]; a != 0 {
		if litIsNeg(l) {
			return a == -1
		}
		return a == 1
	}
	if litIsNeg(l) {
		s.assign[v] = -1
	} else {
		s.assign[v] = 1
	}
	s.phase[v] = s.assign[v]
	s.level[v] = int32(len(s.trailLim))
	s.reason[v] = reason
	s.trailPos[v] = int32(len(s.trail))
	s.trail = append(s.trail, l)
	return true
}

func (s *cdclSolver) newDecisionLevel() {
	s.trailLim = append(s.trailLim, int32(len(s.trail)))
}

// backtrack removes every assignment made above targetLevel (keeping
// targetLevel itself). The caller must not request a level above the current
// one.
func (s *cdclSolver) backtrack(targetLevel int) {
	if targetLevel >= len(s.trailLim) {
		return
	}
	// trailLim[targetLevel] is the length of the trail when the next decision
	// level began; keeping the trail up to there keeps level 0 (and any levels
	// up to targetLevel) intact.
	cut := int(s.trailLim[targetLevel])
	for i := len(s.trail) - 1; i >= cut; i-- {
		v := varOf(s.trail[i])
		s.assign[v] = 0
		s.level[v] = 0
		s.reason[v] = -1
		s.trailPos[v] = -1
	}
	s.trail = s.trail[:cut]
	s.trailLim = s.trailLim[:targetLevel]
	if s.qhead > cut {
		s.qhead = cut
	}
}

func (s *cdclSolver) bump(v int) {
	s.activity[v] += s.varInc
}

func (s *cdclSolver) decayActivity() {
	s.varInc /= 0.95
	if s.varInc > 1e100 {
		for v := range s.activity {
			s.activity[v] *= 1e-100
		}
		s.varInc *= 1e-100
	}
}

func (s *cdclSolver) recordResolution(a, b []lit32, pivotVar int, out []lit32) {
	s.proof = append(s.proof, ProofStep{
		A:          s.inst.clauseNames(a),
		B:          s.inst.clauseNames(b),
		Pivot:      s.inst.varName[pivotVar],
		Conclusion: s.inst.clauseNames(out),
	})
}

func (s *cdclSolver) addClause(lits []lit32) int32 {
	ci := int32(len(s.clauses))
	s.clauses = append(s.clauses, lits)
	if len(lits) >= 2 {
		s.watches[lits[0]] = append(s.watches[lits[0]], ci)
		s.watches[lits[1]] = append(s.watches[lits[1]], ci)
	}
	return ci
}

// recordConflict increments the conflict counter and reports whether the
// configured budget has been exceeded.
func (s *cdclSolver) recordConflict() bool {
	s.conflicts++
	if s.opt.MaxConflicts > 0 && s.conflicts > s.opt.MaxConflicts {
		return true
	}
	return false
}

func (s *cdclSolver) budgetError() error {
	return fmt.Errorf("%w: budget of %d conflicts exceeded", ErrBudgetExceeded, s.opt.MaxConflicts)
}

// propagate performs watched-literal unit propagation until a fixpoint or a
// conflict. It returns the index of a falsified clause, or -1.
func (s *cdclSolver) propagate() int32 {
	for s.qhead < len(s.trail) {
		p := s.trail[s.qhead]
		s.qhead++
		falseLit := p ^ 1
		ws := s.watches[falseLit]
		keep := ws[:0]
		for i := 0; i < len(ws); i++ {
			ci := ws[i]
			cl := s.clauses[ci]
			if cl[0] != falseLit {
				if cl[1] != falseLit {
					keep = append(keep, ci)
					continue
				}
				cl[0], cl[1] = cl[1], cl[0]
			}
			if s.litValue(cl[1]) == 1 {
				keep = append(keep, ci)
				continue
			}
			found := false
			for k := 2; k < len(cl); k++ {
				if s.litValue(cl[k]) != -1 {
					cl[0], cl[k] = cl[k], cl[0]
					s.watches[cl[0]] = append(s.watches[cl[0]], ci)
					found = true
					break
				}
			}
			if found {
				continue
			}
			keep = append(keep, ci)
			if s.litValue(cl[1]) == -1 {
				s.watches[falseLit] = append(keep, ws[i+1:]...)
				return ci
			}
			if !s.enqueue(cl[1], ci) {
				s.watches[falseLit] = append(keep, ws[i+1:]...)
				return ci
			}
		}
		s.watches[falseLit] = keep
	}
	return -1
}

// analyze resolves a conflict at a decision level above zero into a learned
// 1-UIP clause. The final clause is exactly the last resolvent, so every
// learned clause is backed by recorded proof steps.
func (s *cdclSolver) analyze(confl int32) ([]lit32, int) {
	curLevel := int32(s.curLevel())
	cur := append([]lit32(nil), s.clauses[confl]...)
	pathC := 0
	p := lit32(0)
	idx := len(s.trail)
	skip := lit32(-1)
	cl := cur
	for {
		for _, q := range cl {
			if q == skip {
				continue
			}
			v := varOf(q)
			if !s.seen[v] {
				s.seen[v] = true
				s.touched = append(s.touched, v)
				s.bump(v)
				if s.level[v] == curLevel {
					pathC++
				}
			}
		}
		for {
			idx--
			if idx < 0 {
				p = -1
				break
			}
			p = s.trail[idx]
			if s.seen[varOf(p)] {
				break
			}
		}
		if p == -1 {
			break
		}
		s.seen[varOf(p)] = false
		pathC--
		if pathC <= 0 {
			break
		}
		ri := s.reason[varOf(p)]
		if ri < 0 {
			break
		}
		cl = s.clauses[ri]
		skip = p
		next := resolveOn(cur, cl, varOf(p))
		s.recordResolution(cur, cl, varOf(p), next)
		cur = next
	}
	for _, v := range s.touched {
		s.seen[v] = false
	}
	s.touched = s.touched[:0]
	learned := cur
	if len(learned) > 0 && p != -1 {
		pv := varOf(p)
		for i, l := range learned {
			if varOf(l) == pv {
				learned[0], learned[i] = learned[i], learned[0]
				break
			}
		}
	}
	backLevel := 0
	for i := 1; i < len(learned); i++ {
		if lv := int(s.level[varOf(learned[i])]); lv > backLevel {
			backLevel = lv
		}
	}
	if len(learned) > 2 {
		best := 1
		for i := 2; i < len(learned); i++ {
			if s.level[varOf(learned[i])] > s.level[varOf(learned[best])] {
				best = i
			}
		}
		learned[1], learned[best] = learned[best], learned[1]
	}
	return learned, backLevel
}

// resolveRootConflict resolves a falsified clause at decision level zero
// against the reasons of its literals. Every literal assigned at level zero
// has a reason (a unit input/learned clause or a propagated clause), so the
// chain always ends with the empty clause.
func (s *cdclSolver) resolveRootConflict(confl int32) bool {
	cur := append([]lit32(nil), s.clauses[confl]...)
	for len(cur) > 0 {
		// Resolve the most recently assigned literal first. Every reason only
		// mentions earlier assignments, so this strictly decreases the largest
		// trail position in the clause and the chain must reach the empty clause.
		best := -1
		bestPos := int32(-1)
		for i, l := range cur {
			if pos := s.trailPos[varOf(l)]; pos > bestPos {
				best = i
				bestPos = pos
			}
		}
		if best < 0 {
			return false
		}
		v := varOf(cur[best])
		ri := s.reason[v]
		if ri < 0 {
			return false
		}
		r := s.clauses[ri]
		next := resolveOn(cur, r, v)
		s.recordResolution(cur, r, v, next)
		cur = next
	}
	return true
}

func (s *cdclSolver) pickBranch() int {
	best := -1
	bestAct := 0.0
	for v := 0; v < len(s.assign); v++ {
		if s.assign[v] != 0 {
			continue
		}
		a := s.activity[v]
		if best < 0 || a > bestAct {
			best = v
			bestAct = a
		}
	}
	return best
}

func (s *cdclSolver) satResult() *Result {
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
	}
}

func (s *cdclSolver) unsatResult() *Result {
	return &Result{
		Status:    StatusUNSAT,
		Conflicts: s.conflicts,
		Decisions: s.decisionsMade,
		Proof:     s.proof,
	}
}

func (s *cdclSolver) run() (*Result, error) {
	nv := len(s.assign)
	s.clauses = s.inst.clauses
	s.watches = make([][]int32, 2*nv)

	// An empty input clause is already a refutation.
	for _, c := range s.clauses {
		if len(c) == 0 {
			if s.recordConflict() {
				return nil, s.budgetError()
			}
			return s.unsatResult(), nil
		}
	}
	for ci, c := range s.clauses {
		if len(c) == 1 {
			continue
		}
		s.watches[c[0]] = append(s.watches[c[0]], int32(ci))
		s.watches[c[1]] = append(s.watches[c[1]], int32(ci))
	}

	// Enqueue every unit clause at level zero, recording its clause as the
	// reason so a contradiction between units has a resolution proof.
	for ci, c := range s.clauses {
		if len(c) != 1 {
			continue
		}
		if s.enqueue(c[0], int32(ci)) {
			continue
		}
		if s.recordConflict() {
			return nil, s.budgetError()
		}
		if !s.resolveRootConflict(int32(ci)) {
			return nil, fmt.Errorf("rimepin internal error: root unit conflict has no reason")
		}
		return s.unsatResult(), nil
	}

	for {
		confl := s.propagate()
		if confl >= 0 {
			if s.recordConflict() {
				return nil, s.budgetError()
			}
			if s.curLevel() == 0 {
				if !s.resolveRootConflict(confl) {
					return nil, fmt.Errorf("rimepin internal error: root conflict has no reason")
				}
				return s.unsatResult(), nil
			}
			learned, backLevel := s.analyze(confl)
			s.decayActivity()
			ci := s.addClause(learned)
			s.backtrack(backLevel)
			if len(learned) == 0 || !s.enqueue(learned[0], ci) {
				return nil, fmt.Errorf("rimepin internal error: learned clause is not asserting")
			}
			continue
		}
		v := s.pickBranch()
		if v < 0 {
			return s.satResult(), nil
		}
		s.decisionsMade++
		s.newDecisionLevel()
		lit := mkLit(v, s.phase[v] < 0)
		s.enqueue(lit, -1)
	}
}
