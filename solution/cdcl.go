package solve

import (
	"fmt"
	"sort"
)

type cdclClause struct {
	lits     []int32
	learnt   bool
	deleted  bool
	lbd      int
	activity float64
}

type varHeap struct {
	vars []int
	pos  []int
	act  []float64
}

func (h *varHeap) init(n int, act []float64) {
	h.vars = h.vars[:0]
	h.pos = make([]int, n)
	for i := range h.pos {
		h.pos[i] = -1
	}
	h.act = act
}

func (h *varHeap) better(a, b int) bool {
	if h.act[a] != h.act[b] {
		return h.act[a] > h.act[b]
	}
	return a < b
}

func (h *varHeap) swap(i, j int) {
	h.vars[i], h.vars[j] = h.vars[j], h.vars[i]
	h.pos[h.vars[i]] = i
	h.pos[h.vars[j]] = j
}

func (h *varHeap) up(i int) {
	for i > 0 {
		p := (i - 1) / 2
		if !h.better(h.vars[i], h.vars[p]) {
			break
		}
		h.swap(i, p)
		i = p
	}
}

func (h *varHeap) down(i int) {
	n := len(h.vars)
	for {
		l := 2*i + 1
		if l >= n {
			break
		}
		r := l + 1
		best := l
		if r < n && h.better(h.vars[r], h.vars[l]) {
			best = r
		}
		if !h.better(h.vars[best], h.vars[i]) {
			break
		}
		h.swap(i, best)
		i = best
	}
}

func (h *varHeap) insert(v int) {
	if h.pos[v] >= 0 {
		return
	}
	h.vars = append(h.vars, v)
	h.pos[v] = len(h.vars) - 1
	h.up(len(h.vars) - 1)
}

func (h *varHeap) remove(v int) {
	i := h.pos[v]
	if i < 0 {
		return
	}
	last := len(h.vars) - 1
	h.swap(i, last)
	h.pos[v] = -1
	h.vars = h.vars[:last]
	if i < last {
		h.up(i)
		h.down(i)
	}
}

func (h *varHeap) increase(v int) {
	if i := h.pos[v]; i >= 0 {
		h.up(i)
	}
}

func (h *varHeap) pop() int {
	if len(h.vars) == 0 {
		return -1
	}
	v := h.vars[0]
	h.remove(v)
	return v
}

type cdclSolver struct {
	inst  *instance
	opt   Options
	nVars int

	clauses []cdclClause
	watches [][]int32

	assigns  []int8
	levels   []int32
	reasons  []int32
	polarity []bool

	trail    []int32
	trailLim []int
	qhead    int

	seen     []bool
	activity []float64
	varInc   float64
	claInc   float64
	heap     varHeap

	learnts []int32

	proof                 []ProofStep
	conflicts             int
	decisions             int
	unsat                 bool
	backjump              int
	analyzeLearnt         []int32
	restartLimit          int
	conflictsSinceRestart int
	reduceLimit           int
}

func newCDCL(inst *instance, opt Options) *cdclSolver {
	n := inst.numVars()
	s := &cdclSolver{
		inst:         inst,
		opt:          opt,
		nVars:        n,
		watches:      make([][]int32, 2*n),
		assigns:      make([]int8, n),
		levels:       make([]int32, n),
		reasons:      make([]int32, n),
		polarity:     make([]bool, n),
		seen:         make([]bool, n),
		activity:     make([]float64, n),
		varInc:       1,
		claInc:       1,
		trailLim:     []int{0},
		restartLimit: 100,
		reduceLimit:  6000,
	}
	for i := range s.reasons {
		s.reasons[i] = -1
	}
	s.heap.init(n, s.activity)
	for v := 0; v < n; v++ {
		s.heap.insert(v)
	}

	// Input clauses reference the parser's immutable arena directly; only
	// learnt clauses allocate fresh literal slices.
	s.clauses = make([]cdclClause, 0, len(inst.clauses)+4096)
	type unitRec struct {
		ci  int32
		lit int32
	}
	units := make([]unitRec, 0, 64)
	// Count watched clauses per literal first so that watch lists never grow.
	counts := make([]int32, 2*n)
	nonUnit := 0
	for _, c := range inst.clauses {
		if len(c) == 0 {
			s.unsat = true
			return s
		}
		if len(c) >= 2 {
			counts[c[0]]++
			counts[c[1]]++
			nonUnit++
		}
	}
	for i, cnt := range counts {
		if cnt > 0 {
			s.watches[i] = make([]int32, 0, cnt)
		}
	}
	for _, c := range inst.clauses {
		ci := int32(len(s.clauses))
		s.clauses = append(s.clauses, cdclClause{lits: c})
		if len(c) == 1 {
			units = append(units, unitRec{ci: ci, lit: c[0]})
			continue
		}
		s.watches[c[0]] = append(s.watches[c[0]], ci)
		s.watches[c[1]] = append(s.watches[c[1]], ci)
	}
	_ = nonUnit
	for _, u := range units {
		if !s.enqueue(u.lit, u.ci) {
			s.deriveEmpty(u.ci)
			s.unsat = true
			return s
		}
	}
	return s
}

func (s *cdclSolver) currentLevel() int { return len(s.trailLim) - 1 }

func (s *cdclSolver) litValue(l int32) int8 {
	a := s.assigns[varOf(l)]
	if a == 0 {
		return 0
	}
	if litIsNeg(l) {
		return -a
	}
	return a
}

func (s *cdclSolver) enqueue(l int32, reason int32) bool {
	v := varOf(l)
	want := int8(1)
	if litIsNeg(l) {
		want = -1
	}
	if s.assigns[v] != 0 {
		return s.assigns[v] == want
	}
	s.assigns[v] = want
	s.levels[v] = int32(s.currentLevel())
	s.reasons[v] = reason
	s.trail = append(s.trail, l)
	s.heap.remove(v)
	return true
}

func (s *cdclSolver) newDecisionLevel() {
	s.trailLim = append(s.trailLim, len(s.trail))
}

func (s *cdclSolver) record(a, b []int32, pivotVar int, out []int32) {
	s.proof = append(s.proof, ProofStep{
		A:          s.inst.clauseNames(a),
		B:          s.inst.clauseNames(b),
		Pivot:      s.inst.varName[pivotVar],
		Conclusion: s.inst.clauseNames(out),
	})
}

func (s *cdclSolver) backtrack(level int) {
	if s.currentLevel() <= level {
		return
	}
	target := s.trailLim[level]
	for i := len(s.trail) - 1; i >= target; i-- {
		l := s.trail[i]
		v := varOf(l)
		s.polarity[v] = litIsNeg(l)
		s.assigns[v] = 0
		s.reasons[v] = -1
		s.levels[v] = 0
		s.heap.insert(v)
	}
	s.trail = s.trail[:target]
	s.trailLim = s.trailLim[:level+1]
	s.qhead = len(s.trail)
}

// propagate performs watched-literal propagation and returns the index of a
// conflicting clause, or -1 when a fixpoint is reached.
func (s *cdclSolver) propagate() int32 {
	for s.qhead < len(s.trail) {
		p := s.trail[s.qhead]
		s.qhead++
		falseLit := p ^ 1
		ws := s.watches[falseLit]
		kept := ws[:0]
		conflict := int32(-1)
		for idx := 0; idx < len(ws); idx++ {
			ci := ws[idx]
			c := &s.clauses[ci]
			if c.deleted {
				continue
			}
			if c.lits[0] == falseLit {
				c.lits[0], c.lits[1] = c.lits[1], c.lits[0]
			}
			if s.litValue(c.lits[0]) == 1 {
				kept = append(kept, ci)
				continue
			}
			found := false
			for k := 2; k < len(c.lits); k++ {
				if s.litValue(c.lits[k]) != -1 {
					c.lits[1], c.lits[k] = c.lits[k], c.lits[1]
					s.watches[c.lits[1]] = append(s.watches[c.lits[1]], ci)
					found = true
					break
				}
			}
			if found {
				continue
			}
			kept = append(kept, ci)
			if s.litValue(c.lits[0]) == -1 {
				kept = append(kept, ws[idx+1:]...)
				conflict = ci
				break
			}
			if !s.enqueue(c.lits[0], ci) {
				kept = append(kept, ws[idx+1:]...)
				conflict = ci
				break
			}
		}
		s.watches[falseLit] = kept
		if conflict >= 0 {
			return conflict
		}
	}
	return -1
}

// deriveEmpty resolves a level-zero conflict clause with the reason clause of
// falsified literals until the empty clause is derived.
func (s *cdclSolver) deriveEmpty(ci int32) error {
	cur := append([]int32(nil), s.clauses[ci].lits...)
	for len(cur) > 0 {
		l := cur[0]
		v := varOf(l)
		r := s.reasons[v]
		if r < 0 {
			return fmt.Errorf("rimepin internal error: level-zero literal without reason")
		}
		next := resolveOn(cur, s.clauses[r].lits, v)
		s.record(cur, s.clauses[r].lits, v, next)
		cur = next
	}
	return nil
}

func (s *cdclSolver) clauseLBD(lits []int32) int {
	seen := make(map[int32]bool, 8)
	for _, l := range lits {
		seen[s.levels[varOf(l)]] = true
	}
	return len(seen)
}

// dropLevelZero resolves away literals that are false at decision level zero.
// They never belong to a learned clause, but they can appear in input clauses
// and reason clauses; removing them keeps every learnt clause derivable by the
// recorded resolution steps.
func (s *cdclSolver) dropLevelZero(cur []int32) ([]int32, error) {
	for {
		found := -1
		for i, l := range cur {
			if s.levels[varOf(l)] == 0 {
				found = i
				break
			}
		}
		if found < 0 {
			return cur, nil
		}
		v := varOf(cur[found])
		r := s.reasons[v]
		if r < 0 {
			return nil, fmt.Errorf("rimepin internal error: level-zero literal without reason")
		}
		next := resolveOn(cur, s.clauses[r].lits, v)
		s.record(cur, s.clauses[r].lits, v, next)
		cur = next
		if len(cur) == 0 {
			return cur, nil
		}
	}
}

// analyze performs first-UIP conflict analysis and records one resolution step
// per resolved reason clause. It returns derivedEmpty when the resolution chain
// produced the empty clause directly.
func (s *cdclSolver) analyze(confl int32) (derivedEmpty bool, err error) {
	cur, err := s.dropLevelZero(append([]int32(nil), s.clauses[confl].lits...))
	if err != nil {
		return false, err
	}
	if len(cur) == 0 {
		return true, nil
	}
	curLevel := int32(s.currentLevel())
	learnt := make([]int32, 1, 16)
	counter := 0
	bumped := make([]int, 0, 16)
	seen := s.seen

	for _, q := range cur {
		v := varOf(q)
		if seen[v] {
			continue
		}
		seen[v] = true
		bumped = append(bumped, v)
		if s.levels[v] == curLevel {
			counter++
		} else if s.levels[v] > 0 {
			learnt = append(learnt, q)
		}
	}

	idx := len(s.trail) - 1
	for {
		for idx >= 0 && !seen[varOf(s.trail[idx])] {
			idx--
		}
		if idx < 0 {
			for _, v := range bumped {
				seen[v] = false
			}
			return false, fmt.Errorf("rimepin internal error: conflict analysis lost the UIP")
		}
		p := s.trail[idx]
		idx--
		vp := varOf(p)
		seen[vp] = false
		counter--
		if counter == 0 {
			learnt[0] = p ^ 1
			break
		}
		r := s.reasons[vp]
		if r < 0 {
			for _, v := range bumped {
				seen[v] = false
			}
			return false, fmt.Errorf("rimepin internal error: decision literal resolved as reason")
		}
		s.clauses[r].activity += s.claInc
		rc := s.clauses[r].lits
		next := resolveOn(cur, rc, vp)
		s.record(cur, rc, vp, next)
		cur, err = s.dropLevelZero(next)
		if err != nil {
			for _, v := range bumped {
				seen[v] = false
			}
			return false, err
		}
		if len(cur) == 0 {
			for _, v := range bumped {
				seen[v] = false
			}
			return true, nil
		}
		for _, q := range rc {
			v := varOf(q)
			if v == vp || seen[v] {
				continue
			}
			seen[v] = true
			bumped = append(bumped, v)
			if s.levels[v] == curLevel {
				counter++
			} else if s.levels[v] > 0 {
				learnt = append(learnt, q)
			}
		}
	}
	s.claInc /= 0.999
	if s.claInc > 1e100 {
		for i := range s.clauses {
			s.clauses[i].activity *= 1e-100
		}
		s.claInc *= 1e-100
	}

	for _, v := range bumped {
		seen[v] = false
		s.activity[v] += s.varInc
	}
	s.varInc /= 0.95
	if s.varInc > 1e100 {
		for i := range s.activity {
			s.activity[i] *= 1e-100
		}
		s.varInc *= 1e-100
	}
	for _, v := range bumped {
		s.heap.increase(v)
	}

	if len(learnt) == 1 {
		s.backjump = 0
		s.analyzeLearnt = learnt
		return false, nil
	}
	maxI := 1
	for i := 2; i < len(learnt); i++ {
		if s.levels[varOf(learnt[i])] > s.levels[varOf(learnt[maxI])] {
			maxI = i
		}
	}
	learnt[1], learnt[maxI] = learnt[maxI], learnt[1]
	s.backjump = int(s.levels[varOf(learnt[1])])
	s.analyzeLearnt = learnt
	return false, nil
}

func (s *cdclSolver) addLearnt(lits []int32) int32 {
	ci := int32(len(s.clauses))
	c := cdclClause{lits: append([]int32(nil), lits...), learnt: true, lbd: s.clauseLBD(lits)}
	s.clauses = append(s.clauses, c)
	if len(lits) >= 2 {
		s.watches[lits[0]] = append(s.watches[lits[0]], ci)
		s.watches[lits[1]] = append(s.watches[lits[1]], ci)
	}
	if len(lits) > 1 {
		s.learnts = append(s.learnts, ci)
	}
	return ci
}

// reduceDB removes the less useful half of the learnt clauses that are not
// currently a propagation reason. Proof steps are already recorded, so dropping
// a clause never invalidates the refutation.
func (s *cdclSolver) reduceDB() {
	locked := make(map[int32]bool)
	for _, l := range s.trail {
		if r := s.reasons[varOf(l)]; r >= 0 {
			locked[r] = true
		}
	}
	cands := make([]int32, 0, len(s.learnts))
	for _, ci := range s.learnts {
		c := &s.clauses[ci]
		if c.deleted || len(c.lits) <= 2 || locked[ci] {
			continue
		}
		cands = append(cands, ci)
	}
	if len(cands) < 4 {
		return
	}
	sort.SliceStable(cands, func(i, j int) bool {
		a, b := &s.clauses[cands[i]], &s.clauses[cands[j]]
		if a.lbd != b.lbd {
			return a.lbd > b.lbd
		}
		return a.activity < b.activity
	})
	drop := make(map[int32]bool)
	for i := 0; i < len(cands)/2; i++ {
		drop[cands[i]] = true
		s.clauses[cands[i]].deleted = true
	}
	for lit := range s.watches {
		w := s.watches[lit]
		kept := w[:0]
		for _, ci := range w {
			if !s.clauses[ci].deleted {
				kept = append(kept, ci)
			}
		}
		s.watches[lit] = kept
	}
	kept := s.learnts[:0]
	for _, ci := range s.learnts {
		if !s.clauses[ci].deleted {
			kept = append(kept, ci)
		}
	}
	s.learnts = kept
}

func (s *cdclSolver) model() *Result {
	asn := make(map[string]string)
	for v := 0; v < s.nVars; v++ {
		if s.assigns[v] == 1 {
			pi := s.inst.varPkg[v]
			vi := s.inst.varVer[v]
			asn[s.inst.pkgs[pi].name] = s.inst.pkgs[pi].versions[vi].text
		}
	}
	return &Result{Status: StatusSAT, Assignment: asn, Conflicts: s.conflicts, Decisions: s.decisions}
}

func (s *cdclSolver) run() (*Result, error) {
	if s.unsat {
		return &Result{Status: StatusUNSAT, Conflicts: s.conflicts, Decisions: s.decisions, Proof: s.proof}, nil
	}
	for {
		confl := s.propagate()
		if confl >= 0 {
			s.conflicts++
			if s.opt.MaxConflicts > 0 && s.conflicts > s.opt.MaxConflicts {
				return nil, fmt.Errorf("%w: budget of %d conflicts exceeded", ErrBudgetExceeded, s.opt.MaxConflicts)
			}
			if s.currentLevel() == 0 {
				if err := s.deriveEmpty(confl); err != nil {
					return nil, err
				}
				return &Result{Status: StatusUNSAT, Conflicts: s.conflicts, Decisions: s.decisions, Proof: s.proof}, nil
			}
			derivedEmpty, aerr := s.analyze(confl)
			if aerr != nil {
				return nil, aerr
			}
			if derivedEmpty {
				return &Result{Status: StatusUNSAT, Conflicts: s.conflicts, Decisions: s.decisions, Proof: s.proof}, nil
			}
			learnt := s.analyzeLearnt
			s.analyzeLearnt = nil
			s.backtrack(s.backjump)
			ci := s.addLearnt(learnt)
			if !s.enqueue(learnt[0], ci) {
				return nil, fmt.Errorf("rimepin internal error: asserting literal rejected after backjump")
			}
			s.conflictsSinceRestart++
			if s.conflictsSinceRestart >= s.restartLimit {
				s.backtrack(0)
				s.conflictsSinceRestart = 0
				s.restartLimit = s.restartLimit*3/2 + 1
			}
			if len(s.learnts) > s.reduceLimit {
				s.reduceDB()
				s.reduceLimit = len(s.learnts) + 2000
			}
			continue
		}
		v := s.heap.pop()
		if v < 0 {
			return s.model(), nil
		}
		if s.assigns[v] != 0 {
			continue
		}
		s.decisions++
		s.newDecisionLevel()
		lit := int32(v) << 1
		if s.polarity[v] {
			lit |= 1
		}
		s.enqueue(lit, -1)
	}
}
