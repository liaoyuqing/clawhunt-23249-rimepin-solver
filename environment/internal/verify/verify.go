// Package verify is an independent checker for Rimepin results. It re-parses
// the registry with its own code, checks SAT assignments against the declared
// semantics, and replays UNSAT resolution proofs against the canonical input
// clause set.
package verify

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	"rimepin/internal/solve"
)

type vreq struct {
	Name  string `json:"name"`
	Range string `json:"range"`
}

type vversion struct {
	Version   string `json:"version"`
	Deps      []vreq `json:"deps"`
	Conflicts []vreq `json:"conflicts"`
}

type vpackage struct {
	Name     string     `json:"name"`
	Versions []vversion `json:"versions"`
}

type vdoc struct {
	Packages []vpackage `json:"packages"`
	Root     []vreq     `json:"root"`
}

type rng struct {
	any   bool
	terms []rterm
}

type rterm struct {
	op  string
	ver [3]int
}

func parseVer(s string) ([3]int, error) {
	var v [3]int
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return v, fmt.Errorf("bad version %q", s)
	}
	for i, p := range parts {
		if len(p) == 0 || len(p) > 7 || (len(p) > 1 && p[0] == '0') {
			return v, fmt.Errorf("bad version %q", s)
		}
		n := 0
		for j := 0; j < len(p); j++ {
			if p[j] < '0' || p[j] > '9' {
				return v, fmt.Errorf("bad version %q", s)
			}
			n = n*10 + int(p[j]-'0')
		}
		if n > 1000000 {
			return v, fmt.Errorf("bad version %q", s)
		}
		v[i] = n
	}
	return v, nil
}

func vless(a, b [3]int) bool {
	for i := 0; i < 3; i++ {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

func vequal(a, b [3]int) bool { return a == b }

func parseRng(s string) (rng, error) {
	var r rng
	if s == "*" {
		r.any = true
		return r, nil
	}
	fields := strings.FieldsFunc(s, func(c rune) bool { return c == ' ' || c == ',' || c == '\t' })
	if len(fields) == 0 || len(fields) > 8 {
		return r, fmt.Errorf("bad range %q", s)
	}
	for _, f := range fields {
		op := ""
		for _, cand := range []string{">=", "<=", ">", "<", "="} {
			if strings.HasPrefix(f, cand) {
				op = cand
				break
			}
		}
		if op == "" {
			return r, fmt.Errorf("bad range %q", s)
		}
		v, err := parseVer(f[len(op):])
		if err != nil {
			return r, err
		}
		r.terms = append(r.terms, rterm{op: op, ver: v})
	}
	return r, nil
}

func (r rng) match(v [3]int) bool {
	if r.any {
		return true
	}
	for _, t := range r.terms {
		switch t.op {
		case ">=":
			if vless(v, t.ver) {
				return false
			}
		case ">":
			if !vless(t.ver, v) {
				return false
			}
		case "<=":
			if vless(t.ver, v) {
				return false
			}
		case "<":
			if !vless(v, t.ver) {
				return false
			}
		case "=":
			if !vequal(v, t.ver) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

type model struct {
	order  []string
	vers   map[string]map[string][3]int // pkg -> version -> parsed
	vs     map[string][][3]int          // pkg -> parsed versions in input order
	vtext  map[string][]string          // pkg -> version strings in input order
	parsed map[string]map[string]struct {
		ver  [3]int
		deps []struct {
			name string
			r    rng
		}
		confs []struct {
			name string
			r    rng
		}
	}
	root []struct {
		name string
		r    rng
	}
}

func buildModel(raw []byte) (*model, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var doc vdoc
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, fmt.Errorf("trailing data")
	}
	if doc.Packages == nil {
		return nil, fmt.Errorf("packages missing")
	}
	m := &model{
		vers:  map[string]map[string][3]int{},
		vs:    map[string][][3]int{},
		vtext: map[string][]string{},
		parsed: map[string]map[string]struct {
			ver  [3]int
			deps []struct {
				name string
				r    rng
			}
			confs []struct {
				name string
				r    rng
			}
		}{},
	}
	for _, p := range doc.Packages {
		if _, dup := m.vers[p.Name]; dup {
			return nil, fmt.Errorf("duplicate package %q", p.Name)
		}
		if len(p.Versions) == 0 {
			return nil, fmt.Errorf("package %q has no versions", p.Name)
		}
		m.order = append(m.order, p.Name)
		m.vers[p.Name] = map[string][3]int{}
		m.parsed[p.Name] = map[string]struct {
			ver  [3]int
			deps []struct {
				name string
				r    rng
			}
			confs []struct {
				name string
				r    rng
			}
		}{}
		for _, v := range p.Versions {
			nv, err := parseVer(v.Version)
			if err != nil {
				return nil, err
			}
			if _, dup := m.vers[p.Name][v.Version]; dup {
				return nil, fmt.Errorf("duplicate version %s@%s", p.Name, v.Version)
			}
			m.vers[p.Name][v.Version] = nv
			m.vs[p.Name] = append(m.vs[p.Name], nv)
			m.vtext[p.Name] = append(m.vtext[p.Name], v.Version)
			entry := struct {
				ver  [3]int
				deps []struct {
					name string
					r    rng
				}
				confs []struct {
					name string
					r    rng
				}
			}{ver: nv}
			for _, d := range v.Deps {
				r, err := parseRng(d.Range)
				if err != nil {
					return nil, err
				}
				entry.deps = append(entry.deps, struct {
					name string
					r    rng
				}{d.Name, r})
			}
			for _, c := range v.Conflicts {
				r, err := parseRng(c.Range)
				if err != nil {
					return nil, err
				}
				entry.confs = append(entry.confs, struct {
					name string
					r    rng
				}{c.Name, r})
			}
			m.parsed[p.Name][v.Version] = entry
		}
	}
	for _, r := range doc.Root {
		rr, err := parseRng(r.Range)
		if err != nil {
			return nil, err
		}
		m.root = append(m.root, struct {
			name string
			r    rng
		}{r.Name, rr})
	}
	// Validate every referenced package.
	for _, p := range m.order {
		for _, v := range m.vtext[p] {
			e := m.parsed[p][v]
			for _, d := range e.deps {
				if _, ok := m.vers[d.name]; !ok {
					return nil, fmt.Errorf("unknown package %q", d.name)
				}
			}
			for _, c := range e.confs {
				if _, ok := m.vers[c.name]; !ok {
					return nil, fmt.Errorf("unknown package %q", c.name)
				}
			}
		}
	}
	for _, r := range m.root {
		if _, ok := m.vers[r.name]; !ok {
			return nil, fmt.Errorf("unknown package %q", r.name)
		}
	}
	return m, nil
}

// InputInfo reports the package, version and root counts of a registry.
func InputInfo(raw []byte) (packages, versions, root int, err error) {
	m, err := buildModel(raw)
	if err != nil {
		return 0, 0, 0, err
	}
	for _, p := range m.order {
		versions += len(m.vtext[p])
	}
	return len(m.order), versions, len(m.root), nil
}

func checkSAT(m *model, asn map[string]string) error {
	for name, ver := range asn {
		nv, ok := m.vers[name][ver]
		if !ok {
			return fmt.Errorf("assignment picks unknown version %s@%s", name, ver)
		}
		_ = nv
		e := m.parsed[name][ver]
		for _, d := range e.deps {
			chosen, ok := asn[d.name]
			if !ok {
				return fmt.Errorf("selected %s@%s requires package %s", name, ver, d.name)
			}
			dv, ok := m.vers[d.name][chosen]
			if !ok || !d.r.match(dv) {
				return fmt.Errorf("selected %s@%s requires %s in range, got %s", name, ver, d.name, chosen)
			}
		}
		for _, c := range e.confs {
			chosen, ok := asn[c.name]
			if !ok {
				continue
			}
			cv, ok := m.vers[c.name][chosen]
			if ok && c.r.match(cv) {
				return fmt.Errorf("selected %s@%s conflicts with %s@%s", name, ver, c.name, chosen)
			}
		}
	}
	for _, r := range m.root {
		chosen, ok := asn[r.name]
		if !ok {
			return fmt.Errorf("root requires %s but it is not selected", r.name)
		}
		cv := m.vers[r.name][chosen]
		if !r.r.match(cv) {
			return fmt.Errorf("root requires %s in range, got %s", r.name, chosen)
		}
	}
	return nil
}

func clauseKey(lits []string) string {
	s := append([]string(nil), lits...)
	sort.Strings(s)
	return strings.Join(s, "\x1f")
}

// inputClauses builds the canonical set of input clauses. A clause is a set of
// literals; tautologies are omitted and the empty clause is kept.
func inputClauses(m *model) (map[string]struct{}, map[string][]string) {
	set := map[string]struct{}{}
	byKey := map[string][]string{}
	add := func(lits []string) {
		seen := map[string]bool{}
		out := make([]string, 0, len(lits))
		for _, l := range lits {
			if seen[l] {
				continue
			}
			neg := l
			if strings.HasPrefix(l, "!") {
				neg = l[1:]
			} else {
				neg = "!" + l
			}
			if seen[neg] {
				return
			}
			seen[l] = true
			out = append(out, l)
		}
		sort.Strings(out)
		k := strings.Join(out, "\x1f")
		set[k] = struct{}{}
		byKey[k] = out
	}
	lit := func(pkg, ver string, neg bool) string {
		s := pkg + "@" + ver
		if neg {
			return "!" + s
		}
		return s
	}
	// at most one version per package
	for _, p := range m.order {
		vs := m.vtext[p]
		for i := 0; i < len(vs); i++ {
			for j := i + 1; j < len(vs); j++ {
				add([]string{lit(p, vs[i], true), lit(p, vs[j], true)})
			}
		}
	}
	// root requirements
	for _, r := range m.root {
		var pos []string
		match := map[string]bool{}
		for _, v := range m.vtext[r.name] {
			if r.r.match(m.vers[r.name][v]) {
				pos = append(pos, lit(r.name, v, false))
				match[v] = true
			}
		}
		add(pos)
		for _, v := range m.vtext[r.name] {
			if !match[v] {
				add([]string{lit(r.name, v, true)})
			}
		}
	}
	// dependencies and conflicts
	for _, p := range m.order {
		for _, v := range m.vtext[p] {
			e := m.parsed[p][v]
			for _, d := range e.deps {
				lits := []string{lit(p, v, true)}
				for _, w := range m.vtext[d.name] {
					if d.r.match(m.vers[d.name][w]) {
						lits = append(lits, lit(d.name, w, false))
					}
				}
				add(lits)
			}
			for _, c := range e.confs {
				for _, w := range m.vtext[c.name] {
					if c.r.match(m.vers[c.name][w]) {
						add([]string{lit(p, v, true), lit(c.name, w, true)})
					}
				}
			}
		}
	}
	return set, byKey
}

type varRef struct {
	pkg string
	ver [3]int
}

func parseLit(m *model, l string) (varRef, bool, error) {
	neg := false
	s := l
	if strings.HasPrefix(s, "!") {
		neg = true
		s = s[1:]
	}
	at := strings.LastIndex(s, "@")
	if at <= 0 {
		return varRef{}, false, fmt.Errorf("bad literal %q", l)
	}
	name := s[:at]
	ver := s[at+1:]
	nv, ok := m.vers[name][ver]
	if !ok {
		return varRef{}, false, fmt.Errorf("literal names unknown version %q", l)
	}
	return varRef{name, nv}, neg, nil
}

func replay(m *model, proof []solve.ProofStep) error {
	known, _ := inputClauses(m)
	_, emptyInput := known[""]
	if len(proof) == 0 {
		if emptyInput {
			return nil
		}
		return fmt.Errorf("UNSAT without resolution proof")
	}
	lastEmpty := false
	for idx, st := range proof {
		a, b := st.A, st.B
		if _, ok := known[clauseKey(a)]; !ok {
			return fmt.Errorf("proof step %d: first premise is not an input or derived clause", idx)
		}
		if _, ok := known[clauseKey(b)]; !ok {
			return fmt.Errorf("proof step %d: second premise is not an input or derived clause", idx)
		}
		pv, _, err := parseLit(m, st.Pivot)
		if err != nil {
			return fmt.Errorf("proof step %d: %v", idx, err)
		}
		scanPivot := func(clause []string) (hasPos, hasNeg bool, err error) {
			for _, l := range clause {
				ref, neg, perr := parseLit(m, l)
				if perr != nil {
					return false, false, perr
				}
				if ref != pv {
					continue
				}
				if neg {
					hasNeg = true
				} else {
					hasPos = true
				}
			}
			return hasPos, hasNeg, nil
		}
		posA, negA, err := scanPivot(a)
		if err != nil {
			return fmt.Errorf("proof step %d: %v", idx, err)
		}
		posB, negB, err := scanPivot(b)
		if err != nil {
			return fmt.Errorf("proof step %d: %v", idx, err)
		}
		if !((posA && negB && !negA && !posB) || (negA && posB && !posA && !negB)) {
			return fmt.Errorf("proof step %d: premises do not carry complementary polarities of pivot %q", idx, st.Pivot)
		}
		want := map[string]bool{}
		for _, l := range append(append([]string{}, a...), b...) {
			ref, _, perr := parseLit(m, l)
			if perr != nil {
				return fmt.Errorf("proof step %d: %v", idx, perr)
			}
			if ref == pv {
				continue
			}
			want[l] = true
		}
		got := map[string]bool{}
		for _, l := range st.Conclusion {
			if _, _, perr := parseLit(m, l); perr != nil {
				return fmt.Errorf("proof step %d: %v", idx, perr)
			}
			got[l] = true
		}
		if len(got) != len(want) {
			return fmt.Errorf("proof step %d: conclusion is not the resolvent on %q", idx, st.Pivot)
		}
		for l := range want {
			if !got[l] {
				return fmt.Errorf("proof step %d: conclusion is not the resolvent on %q", idx, st.Pivot)
			}
		}
		k := clauseKey(st.Conclusion)
		known[k] = struct{}{}
		lastEmpty = k == ""
	}
	if !lastEmpty {
		return fmt.Errorf("UNSAT proof does not end with the empty clause")
	}
	return nil
}

// Check verifies one solver result for one registry document.
func Check(raw []byte, res *solve.Result) error {
	if res == nil {
		return fmt.Errorf("nil result")
	}
	m, err := buildModel(raw)
	if err != nil {
		return fmt.Errorf("registry: %v", err)
	}
	switch res.Status {
	case solve.StatusSAT:
		if res.Assignment == nil {
			return fmt.Errorf("SAT result has no assignment")
		}
		return checkSAT(m, res.Assignment)
	case solve.StatusUNSAT:
		return replay(m, res.Proof)
	default:
		return fmt.Errorf("unknown status %q", res.Status)
	}
}
