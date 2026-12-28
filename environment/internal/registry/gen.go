// Package registry generates the deterministic synthetic registries used by
// the Rimepin benchmark. Every instance is produced from a fixed seed: no real
// registry metadata is read and no external data is used.
package registry

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
)

// Params controls the shape of every generated instance.
type Params struct {
	Packages int     `json:"packages"`
	Vars     int     `json:"vars"`
	EdgeProb float64 `json:"edge_prob"`
	MinVer   int     `json:"min_ver"`
	MaxVer   int     `json:"max_ver"`
}

// SeedSpec names one instance.
type SeedSpec struct {
	ID   string `json:"id"`
	Kind string `json:"kind"` // "sat" or "unsat"
	Seed int64  `json:"seed"`
}

// SeedFile is the committed benchmark description.
type SeedFile struct {
	Params Params     `json:"params"`
	Seeds  []SeedSpec `json:"seeds"`
}

type wireDoc struct {
	Packages []wirePackage `json:"packages"`
	Root     []wireReq     `json:"root"`
}

type wirePackage struct {
	Name     string        `json:"name"`
	Versions []wireVersion `json:"versions"`
}

type wireVersion struct {
	Version   string    `json:"version"`
	Deps      []wireReq `json:"deps"`
	Conflicts []wireReq `json:"conflicts"`
}

type wireReq struct {
	Name  string `json:"name"`
	Range string `json:"range"`
}

func pkgName(i int) string { return fmt.Sprintf("pkg-%03d", i) }

func verText(rank int) string { return fmt.Sprintf("%d.0.0", rank) }

type graph struct {
	n     int
	adj   [][]int
	edges [][2]int
}

// threeColorable decides 3-colourability of a small graph by exhaustive search.
// It is used only while generating UNSAT instances to guarantee that the emitted
// registry really is unsatisfiable.
func threeColorable(g graph) bool {
	n := g.n
	colors := make([]int, n)
	for i := range colors {
		colors[i] = -1
	}
	var rec func(v int) bool
	rec = func(v int) bool {
		if v == n {
			return true
		}
		for c := 0; c < 3; c++ {
			ok := true
			for _, u := range g.adj[v] {
				if u < v && colors[u] == c {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
			colors[v] = c
			if rec(v + 1) {
				return true
			}
			colors[v] = -1
		}
		return false
	}
	return rec(0)
}

// Difficulty calibration constants. starterCost models precisely how the
// starter's decision and conflict counters evolve on the vertex-colouring
// part of an instance; a candidate graph is accepted only when that cost
// falls inside the band for its kind. The bands are fixed for every run.
const (
	SatCostLo   = 1000
	SatCostHi   = 1200
	UnsatCostLo = 1800
	UnsatCostHi = 2100

	maxGraphAttempts = 4000
)

// starterCost replays the starter's search on the vertex sub-problem: it
// visits vertices in package order, tries the three colour versions from the
// highest rank down, rescans for a falsified conflict clause before each
// decision, and resolves the refutations of failed branches. Decisions plus
// conflicts is the work the starter reports; for a satisfiable graph one
// decision per root-pinned filler package is added. Once the running count
// passes cap the replay stops and cap+1 is returned.
func starterCost(g graph, filler, cap int) int {
	n := g.n
	colors := make([]int, n)
	for i := range colors {
		colors[i] = -1
	}
	decisions, conflicts := 0, 0
	aborted := false
	type outcome struct {
		ref []int
		sat bool
	}
	contains := func(c []int, l int) bool {
		for _, x := range c {
			if x == l {
				return true
			}
		}
		return false
	}
	resolve := func(a, b []int, v int) []int {
		out := make([]int, 0, len(a)+len(b))
		for _, l := range a {
			if l>>1 != v && !contains(out, l) {
				out = append(out, l)
			}
		}
		for _, l := range b {
			if l>>1 != v && !contains(out, l) {
				out = append(out, l)
			}
		}
		return out
	}
	var search func() outcome
	search = func() outcome {
		if aborted {
			return outcome{}
		}
		// First falsified clause in clause order: the conflict clauses of
		// package i, in adjacency order.
		for i := 0; i < n; i++ {
			if colors[i] < 0 {
				continue
			}
			c := colors[i]
			for _, j := range g.adj[i] {
				if colors[j] == c {
					conflicts++
					if decisions+conflicts > cap {
						aborted = true
					}
					return outcome{ref: []int{(i*3+c)*2 + 1, (j*3+c)*2 + 1}}
				}
			}
		}
		v := -1
		for k := 0; k < n; k++ {
			if colors[k] < 0 {
				v = k
				break
			}
		}
		if v < 0 {
			return outcome{sat: true}
		}
		req := []int{(v*3 + 2) * 2, (v*3 + 1) * 2, (v*3 + 0) * 2}
		var branches [][]int
		for c := 2; c >= 0; c-- {
			decisions++
			if decisions+conflicts > cap {
				aborted = true
				return outcome{}
			}
			colors[v] = c
			child := search()
			if aborted {
				return outcome{}
			}
			if child.sat {
				return outcome{sat: true}
			}
			colors[v] = -1
			if !contains(child.ref, (v*3+c)*2+1) {
				return child
			}
			branches = append(branches, child.ref)
		}
		cur := req
		for k, c := range []int{2, 1, 0} {
			cur = resolve(cur, branches[k], v*3+c)
		}
		return outcome{ref: cur}
	}
	result := search()
	if aborted {
		return cap + 1
	}
	cost := decisions + conflicts
	if result.sat {
		cost += filler
	}
	return cost
}

type rng struct{ *rand.Rand }

func (r rng) pickRange(targetMin, targetMax int) string {
	// pick a narrow version window [lo, hi] with hi-lo in {0,1,2}
	width := r.Intn(3)
	lo := targetMin + r.Intn(targetMax-targetMin+1-width)
	hi := lo + width
	if lo == hi {
		return fmt.Sprintf("=%d.0.0", lo)
	}
	return fmt.Sprintf(">=%d.0.0 <=%d.0.0", lo, hi)
}

// Generate builds one instance JSON document. The returned bool reports
// whether the instance is satisfiable according to the generator's own
// bookkeeping (true for planted SAT instances, false for verified UNSAT ones).
func Generate(p Params, spec SeedSpec) ([]byte, bool, error) {
	if p.Packages < p.Vars+2 || p.Vars < 3 {
		return nil, false, fmt.Errorf("bad params: packages=%d vars=%d", p.Packages, p.Vars)
	}
	r := rng{rand.New(rand.NewSource(spec.Seed))}
	P := p.Packages
	n := p.Vars
	nFiller := P - n

	// Version counts per package, all inside [MinVer, MaxVer]. Ninety percent
	// of the packages sit near the minimum, eight percent in a middle band and
	// two percent carry a large registry entry so that the full range of
	// version counts is exercised.
	verCount := make([]int, P)
	for i := 0; i < P; i++ {
		band := r.Float64()
		lo, hi := p.MinVer, p.MinVer+4
		if hi > p.MaxVer {
			hi = p.MaxVer
		}
		if p.MaxVer-p.MinVer >= 32 {
			if band >= 0.90 && band < 0.98 {
				lo, hi = p.MinVer+8, p.MinVer+16
			} else if band >= 0.98 {
				lo, hi = p.MaxVer-32, p.MaxVer
			}
		}
		if hi > p.MaxVer {
			hi = p.MaxVer
		}
		if lo < p.MinVer {
			lo = p.MinVer
		}
		verCount[i] = lo + r.Intn(hi-lo+1)
	}
	// Designated version for filler packages (root pins them to this version).
	designated := make([]int, P)
	for i := n; i < P; i++ {
		designated[i] = 1 + r.Intn(verCount[i])
	}
	// Build the graph. Only graphs whose starter search cost lies in the
	// calibrated band are accepted, so every benchmark instance puts the
	// starter at a comparable, non-trivial amount of work.
	const maxDegree = 14
	costLo, costHi := SatCostLo, SatCostHi
	if spec.Kind == "unsat" {
		costLo, costHi = UnsatCostLo, UnsatCostHi
	}
	var g graph
	accepted := false
	for attempt := 0; attempt < maxGraphAttempts && !accepted; attempt++ {
		// Fresh planted colours per attempt for SAT instances (unused for UNSAT):
		// the candidate graphs are a random planted sample, so the accepted cost
		// band is reachable from every stream position.
		planted := make([]int, n)
		for i := range planted {
			planted[i] = r.Intn(3)
		}
		g = graph{n: n, adj: make([][]int, n)}
		for i := 0; i < n; i++ {
			for j := i + 1; j < n; j++ {
				if len(g.adj[i]) >= maxDegree || len(g.adj[j]) >= maxDegree {
					continue
				}
				if spec.Kind == "sat" && planted[i] == planted[j] {
					continue
				}
				if r.Float64() < p.EdgeProb {
					g.adj[i] = append(g.adj[i], j)
					g.adj[j] = append(g.adj[j], i)
					g.edges = append(g.edges, [2]int{i, j})
				}
			}
		}
		if spec.Kind == "unsat" {
			tries := 0
			for threeColorable(g) {
				tries++
				if tries > 4000 {
					break
				}
				// Add fresh random edges until the graph stops being 3-colourable.
				for k := 0; k < 3; k++ {
					i := r.Intn(n)
					j := r.Intn(n)
					if i == j {
						continue
					}
					if i > j {
						i, j = j, i
					}
					dup := false
					for _, u := range g.adj[i] {
						if u == j {
							dup = true
							break
						}
					}
					if dup || len(g.adj[i]) >= maxDegree || len(g.adj[j]) >= maxDegree {
						continue
					}
					g.adj[i] = append(g.adj[i], j)
					g.adj[j] = append(g.adj[j], i)
					g.edges = append(g.edges, [2]int{i, j})
				}
			}
			if threeColorable(g) {
				continue
			}
		}
		cost := starterCost(g, nFiller, costHi+1)
		if cost >= costLo && cost <= costHi {
			accepted = true
		}
	}
	if !accepted {
		return nil, false, fmt.Errorf("could not build a graph in the accepted cost band for %s", spec.ID)
	}

	// Colour rank of colour c for vertex i: ranks verCount[i]-2+c.
	colorRank := func(i, c int) int { return verCount[i] - 2 + c }

	// Precompute neighbour conflicts per (vertex, colour).
	conflictsByColor := make(map[[2]int][]wireReq)
	for i := 0; i < n; i++ {
		for c := 0; c < 3; c++ {
			var reqs []wireReq
			for _, j := range g.adj[i] {
				reqs = append(reqs, wireReq{Name: pkgName(j), Range: fmt.Sprintf("=%d.0.0", colorRank(j, c))})
			}
			conflictsByColor[[2]int{i, c}] = reqs
		}
	}

	doc := wireDoc{Packages: make([]wirePackage, 0, P)}
	for i := 0; i < P; i++ {
		V := verCount[i]
		wp := wirePackage{Name: pkgName(i), Versions: make([]wireVersion, 0, V)}
		order := r.Perm(V)
		for _, idx := range order {
			rank := idx + 1
			wv := wireVersion{Version: verText(rank)}
			isFiller := i >= n
			isFillerDesignated := isFiller && rank == designated[i]
			isActiveVertex := !isFiller && rank >= V-2
			switch {
			case isActiveVertex:
				c := rank - (V - 2)
				// Neutral dependencies on filler packages that root pins.
				nd := 3 + r.Intn(4)
				for k := 0; k < nd; k++ {
					f := n + r.Intn(nFiller)
					wv.Deps = append(wv.Deps, wireReq{Name: pkgName(f), Range: fmt.Sprintf("=%d.0.0", designated[f])})
				}
				wv.Conflicts = append(wv.Conflicts, conflictsByColor[[2]int{i, c}]...)
				if len(wv.Conflicts) == 0 {
					// Every version carries at least one conflict. This one points
					// at a filler version that the root never selects.
					f := n + r.Intn(nFiller)
					bad := 1 + r.Intn(verCount[f])
					if bad == designated[f] {
						bad = bad%verCount[f] + 1
					}
					wv.Conflicts = append(wv.Conflicts, wireReq{Name: pkgName(f), Range: fmt.Sprintf("=%d.0.0", bad)})
				}
			case isFillerDesignated:
				nd := 3 + r.Intn(4)
				for k := 0; k < nd; k++ {
					f := n + r.Intn(nFiller)
					wv.Deps = append(wv.Deps, wireReq{Name: pkgName(f), Range: fmt.Sprintf("=%d.0.0", designated[f])})
				}
				nc := 1 + r.Intn(2)
				for k := 0; k < nc; k++ {
					f := n + r.Intn(nFiller)
					bad := 1 + r.Intn(verCount[f])
					if bad == designated[f] {
						bad = bad%verCount[f] + 1
					}
					wv.Conflicts = append(wv.Conflicts, wireReq{Name: pkgName(f), Range: fmt.Sprintf("=%d.0.0", bad)})
				}
			default:
				// Versions that the root requirements rule out. Their bodies are
				// well formed but never become relevant under the root clauses.
				nd := 3 + r.Intn(4)
				for k := 0; k < nd; k++ {
					t := r.Intn(P)
					if t == i {
						t = (t + 1) % P
					}
					wv.Deps = append(wv.Deps, wireReq{Name: pkgName(t), Range: r.pickRange(1, verCount[t])})
				}
				nc := 1 + r.Intn(2)
				for k := 0; k < nc; k++ {
					t := r.Intn(P)
					if t == i {
						t = (t + 1) % P
					}
					wv.Conflicts = append(wv.Conflicts, wireReq{Name: pkgName(t), Range: r.pickRange(1, verCount[t])})
				}
			}
			wp.Versions = append(wp.Versions, wv)
		}
		doc.Packages = append(doc.Packages, wp)
	}
	doc.Root = make([]wireReq, 0, P)
	for i := 0; i < P; i++ {
		if i < n {
			doc.Root = append(doc.Root, wireReq{Name: pkgName(i), Range: fmt.Sprintf(">=%d.0.0", verCount[i]-2)})
		} else {
			doc.Root = append(doc.Root, wireReq{Name: pkgName(i), Range: fmt.Sprintf("=%d.0.0", designated[i])})
		}
	}

	// The generator keeps dependency and conflict counts within the published limits.
	for _, wp := range doc.Packages {
		for _, wv := range wp.Versions {
			if len(wv.Deps) > 16 || len(wv.Conflicts) > 16 {
				return nil, false, fmt.Errorf("generated version %s@%s violates count limits: deps=%d conflicts=%d", wp.Name, wv.Version, len(wv.Deps), len(wv.Conflicts))
			}
		}
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		return nil, false, err
	}
	out := buf.Bytes()
	sat := spec.Kind == "sat"
	if spec.Kind != "sat" && spec.Kind != "unsat" {
		return nil, false, fmt.Errorf("unknown kind %q", spec.Kind)
	}
	return out, sat, nil
}
