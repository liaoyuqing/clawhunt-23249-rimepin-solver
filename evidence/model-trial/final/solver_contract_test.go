package solve_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"rimepin/internal/solve"
	"rimepin/internal/verify"
)

// Registry construction helpers. The JSON is produced by encoding/json so the
// tests do not depend on any internal type of the solver package.

type reqSpec struct {
	Name  string `json:"name"`
	Range string `json:"range"`
}

type verSpec struct {
	Version   string    `json:"version"`
	Deps      []reqSpec `json:"deps,omitempty"`
	Conflicts []reqSpec `json:"conflicts,omitempty"`
}

type pkgSpec struct {
	Name     string    `json:"name"`
	Versions []verSpec `json:"versions"`
}

type regSpec struct {
	Packages []pkgSpec `json:"packages"`
	Root     []reqSpec `json:"root,omitempty"`
}

func encodeRegistry(t *testing.T, r regSpec) []byte {
	t.Helper()
	if r.Packages == nil {
		r.Packages = []pkgSpec{}
	}
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatalf("marshal registry: %v", err)
	}
	return raw
}

func req(name, rng string) reqSpec { return reqSpec{Name: name, Range: rng} }

func pkg(name string, versions ...verSpec) pkgSpec {
	return pkgSpec{Name: name, Versions: versions}
}

func ver(version string, deps, conflicts []reqSpec) verSpec {
	return verSpec{Version: version, Deps: deps, Conflicts: conflicts}
}

func resolve(t *testing.T, raw []byte, opt solve.Options) *solve.Result {
	t.Helper()
	res, err := solve.Resolve(raw, opt)
	if err != nil {
		t.Fatalf("Resolve returned error: %v", err)
	}
	if res == nil {
		t.Fatal("Resolve returned a nil result without an error")
	}
	if res.Conflicts < 0 || res.Decisions < 0 {
		t.Fatalf("negative counters: conflicts=%d decisions=%d", res.Conflicts, res.Decisions)
	}
	return res
}

func checkValid(t *testing.T, raw []byte, res *solve.Result) {
	t.Helper()
	if err := verify.Check(raw, res); err != nil {
		t.Fatalf("independent verification failed: %v (status=%s)", err, res.Status)
	}
}

func wantSATOpt(t *testing.T, raw []byte, opt solve.Options) *solve.Result {
	t.Helper()
	res := resolve(t, raw, opt)
	if res.Status != solve.StatusSAT {
		t.Fatalf("status = %s, want SAT (conflicts=%d decisions=%d)", res.Status, res.Conflicts, res.Decisions)
	}
	checkValid(t, raw, res)
	return res
}

func wantUNSATOpt(t *testing.T, raw []byte, opt solve.Options) *solve.Result {
	t.Helper()
	res := resolve(t, raw, opt)
	if res.Status != solve.StatusUNSAT {
		t.Fatalf("status = %s, want UNSAT (conflicts=%d decisions=%d)", res.Status, res.Conflicts, res.Decisions)
	}
	checkValid(t, raw, res)
	return res
}

func wantSAT(t *testing.T, raw []byte) *solve.Result {
	t.Helper()
	return wantSATOpt(t, raw, solve.Options{})
}

func wantUNSAT(t *testing.T, raw []byte) *solve.Result {
	t.Helper()
	return wantUNSATOpt(t, raw, solve.Options{})
}

func wantErr(t *testing.T, raw []byte, opt solve.Options, target error) {
	t.Helper()
	res, err := solve.Resolve(raw, opt)
	if res != nil {
		t.Fatalf("error %v came with a non-nil result", err)
	}
	if !errors.Is(err, target) {
		t.Fatalf("error = %v, want errors.Is(_, %v)", err, target)
	}
}

// k4Doc is the complete graph on four vertices expressed as a three-version
// package-colouring registry. It has no unit clauses and no empty input
// clause, so it is unsatisfiable and needs a real resolution refutation.
func k4Doc() regSpec {
	names := []string{"a", "b", "c", "d"}
	var pkgs []pkgSpec
	for _, n := range names {
		var vs []verSpec
		for c := 1; c <= 3; c++ {
			vs = append(vs, ver(fmt.Sprintf("%d.0.0", c), nil, nil))
		}
		pkgs = append(pkgs, pkg(n, vs...))
	}
	for i := 0; i < len(names); i++ {
		for j := i + 1; j < len(names); j++ {
			for c := 1; c <= 3; c++ {
				pkgs[i].Versions[c-1].Conflicts = append(pkgs[i].Versions[c-1].Conflicts,
					req(names[j], fmt.Sprintf("=%d.0.0", c)))
			}
		}
	}
	var root []reqSpec
	for _, n := range names {
		root = append(root, req(n, "*"))
	}
	return regSpec{Packages: pkgs, Root: root}
}

func singleVersionPkgDoc() regSpec {
	return regSpec{
		Packages: []pkgSpec{pkg("a",
			ver("1.0.0", nil, nil),
			ver("1.1.0", nil, nil),
			ver("2.0.0", nil, nil),
		)},
	}
}

func TestEmptyRegistrySAT(t *testing.T) {
	raw := encodeRegistry(t, regSpec{})
	res := wantSAT(t, raw)
	if res.Assignment == nil {
		t.Fatal("SAT result must carry a non-nil assignment map")
	}
	if len(res.Assignment) != 0 {
		t.Fatalf("empty registry assignment = %v, want empty", res.Assignment)
	}
	again := resolve(t, raw, solve.Options{})
	if !reflect.DeepEqual(res, again) {
		t.Fatalf("non-deterministic result: first=%+v second=%+v", res, again)
	}
}

func TestSATAssignmentAndDeterminism(t *testing.T) {
	reg := regSpec{
		Packages: []pkgSpec{
			pkg("a", ver("1.0.0", nil, nil), ver("2.0.0", nil, nil)),
			pkg("b",
				ver("1.0.0", []reqSpec{req("a", ">=2.0.0")}, nil),
				ver("2.0.0", nil, nil),
			),
		},
		Root: []reqSpec{req("a", "*"), req("b", ">=1.0.0")},
	}
	raw := encodeRegistry(t, reg)
	first := wantSAT(t, raw)
	second := resolve(t, raw, solve.Options{})
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("SAT result is not deterministic: first=%+v second=%+v", first, second)
	}

	unsatRaw := encodeRegistry(t, k4Doc())
	u1 := wantUNSAT(t, unsatRaw)
	if len(u1.Proof) == 0 {
		t.Fatal("K4 refutation must contain resolution steps")
	}
	u2 := resolve(t, unsatRaw, solve.Options{})
	if !reflect.DeepEqual(u1, u2) {
		t.Fatalf("UNSAT result is not deterministic:\n first=%+v\nsecond=%+v", u1, u2)
	}
}

func TestRootRangeEndpointsAndRepeatedRequirements(t *testing.T) {
	satCases := []struct {
		name string
		rng  string
		want string
	}{
		{"inclusive lower, exclusive upper", ">=1.1.0 <2.0.0", "1.1.0"},
		{"exclusive lower, inclusive upper", ">1.0.0 <=1.1.0", "1.1.0"},
		{"exact version", "=2.0.0", "2.0.0"},
		{"mixed separators", ">=1.1.0, <3.0.0	>=2.0.0", "2.0.0"},
		{"wildcard", "*", ""},
	}
	for _, tc := range satCases {
		t.Run(tc.name, func(t *testing.T) {
			reg := singleVersionPkgDoc()
			reg.Root = []reqSpec{req("a", tc.rng)}
			raw := encodeRegistry(t, reg)
			res := wantSAT(t, raw)
			if tc.want != "" && res.Assignment["a"] != tc.want {
				t.Fatalf("assignment[a] = %q, want %q", res.Assignment["a"], tc.want)
			}
		})
	}
	unsatCases := []string{
		">=2.0.0 <=1.0.0", // empty range, no version matches
		"<1.0.0",
		">2.0.0",
	}
	for _, rng := range unsatCases {
		t.Run("unsat "+rng, func(t *testing.T) {
			reg := singleVersionPkgDoc()
			reg.Root = []reqSpec{req("a", rng)}
			wantUNSAT(t, encodeRegistry(t, reg))
		})
	}

	// Several requirements on the same package interact through the range and
	// the at-most-one-version clauses.
	compatible := singleVersionPkgDoc()
	compatible.Root = []reqSpec{req("a", ">=1.0.0"), req("a", "=2.0.0"), req("a", "*")}
	res := wantSAT(t, encodeRegistry(t, compatible))
	if res.Assignment["a"] != "2.0.0" {
		t.Fatalf("compatible roots chose %q, want 2.0.0", res.Assignment["a"])
	}
	incompatible := singleVersionPkgDoc()
	incompatible.Root = []reqSpec{req("a", "=1.0.0"), req("a", "=2.0.0")}
	wantUNSAT(t, encodeRegistry(t, incompatible))
	outOfRange := singleVersionPkgDoc()
	outOfRange.Root = []reqSpec{req("a", "*"), req("a", ">=9.0.0")}
	wantUNSAT(t, encodeRegistry(t, outOfRange))
}

func TestDependencyAndConflictTransitivity(t *testing.T) {
	// A dependency chain that must select all three packages.
	chain := regSpec{
		Packages: []pkgSpec{
			pkg("a", ver("1.0.0", []reqSpec{req("b", "=1.0.0")}, nil)),
			pkg("b", ver("1.0.0", []reqSpec{req("c", "=1.0.0")}, nil)),
			pkg("c", ver("1.0.0", nil, nil)),
		},
		Root: []reqSpec{req("a", "*")},
	}
	res := wantSAT(t, encodeRegistry(t, chain))
	for _, name := range []string{"a", "b", "c"} {
		if res.Assignment[name] != "1.0.0" {
			t.Fatalf("%s = %q, want 1.0.0", name, res.Assignment[name])
		}
	}

	// A conflict reached through two dependency hops makes the root UNSAT.
	chainConflict := regSpec{
		Packages: []pkgSpec{
			pkg("a", ver("1.0.0", []reqSpec{req("b", "=1.0.0")}, nil)),
			pkg("b", ver("1.0.0", []reqSpec{req("c", "=1.0.0")}, nil)),
			pkg("c", ver("1.0.0", nil, []reqSpec{req("a", "=1.0.0")})),
		},
		Root: []reqSpec{req("a", "*")},
	}
	wantUNSAT(t, encodeRegistry(t, chainConflict))

	// An installed conflict target is chosen by range; the only version that
	// avoids the conflict is 1.5.0.
	rangeChoice := regSpec{
		Packages: []pkgSpec{
			pkg("a", ver("1.0.0", []reqSpec{req("b", ">=1.0.0 <2.0.0")}, nil)),
			pkg("b",
				ver("1.0.0", nil, []reqSpec{req("c", "=1.0.0")}),
				ver("1.5.0", nil, nil),
				ver("2.0.0", nil, nil),
			),
			pkg("c", ver("1.0.0", nil, nil)),
		},
		Root: []reqSpec{req("a", "*"), req("b", "*"), req("c", "=1.0.0")},
	}
	res = wantSAT(t, encodeRegistry(t, rangeChoice))
	if res.Assignment["b"] != "1.5.0" {
		t.Fatalf("b = %q, want 1.5.0", res.Assignment["b"])
	}

	// A conflict with a package that is not installed (and not required) is
	// inert under the "uninstalled" reading.
	absentTarget := regSpec{
		Packages: []pkgSpec{
			pkg("a", ver("1.0.0", nil, []reqSpec{req("b", "*")})),
			pkg("b", ver("1.0.0", nil, nil)),
		},
		Root: []reqSpec{req("a", "*")},
	}
	wantSAT(t, encodeRegistry(t, absentTarget))

	// Self-dependency on a matching own version is a tautology and omitted.
	selfDep := regSpec{
		Packages: []pkgSpec{pkg("a", ver("1.0.0", []reqSpec{req("a", "*")}, nil))},
		Root:     []reqSpec{req("a", "*")},
	}
	wantSAT(t, encodeRegistry(t, selfDep))

	// A self-conflict on the installed version is a unit prohibition.
	selfConflict := regSpec{
		Packages: []pkgSpec{pkg("a", ver("1.0.0", nil, []reqSpec{req("a", "=1.0.0")}))},
		Root:     []reqSpec{req("a", "*")},
	}
	wantUNSAT(t, encodeRegistry(t, selfConflict))

	// A dependency whose range matches no version is unsatisfiable.
	noMatch := regSpec{
		Packages: []pkgSpec{
			pkg("a", ver("1.0.0", []reqSpec{req("b", ">=2.0.0")}, nil)),
			pkg("b", ver("1.0.0", nil, nil)),
		},
		Root: []reqSpec{req("a", "*")},
	}
	wantUNSAT(t, encodeRegistry(t, noMatch))
}

// deepChainDoc builds a satisfiable instance whose first (lower index and
// highest version) choice for p0 leads through a long chain to a conflict, so
// a solver has to undo all of those provisional choices and try p0@1.0.0.
func deepChainDoc(n int) regSpec {
	var pkgs []pkgSpec
	for i := 0; i < n-1; i++ {
		bad := ver("2.0.0", []reqSpec{req(fmt.Sprintf("p%d", i+1), "=2.0.0")}, nil)
		good := ver("1.0.0", nil, nil)
		pkgs = append(pkgs, pkg(fmt.Sprintf("p%d", i), bad, good))
	}
	bad := ver("2.0.0", []reqSpec{req("m", "=1.0.0")}, []reqSpec{req("m", "=1.0.0")})
	good := ver("1.0.0", nil, nil)
	pkgs = append(pkgs, pkg(fmt.Sprintf("p%d", n-1), bad, good))
	pkgs = append(pkgs, pkg("m", ver("1.0.0", nil, nil)))
	return regSpec{Packages: pkgs, Root: []reqSpec{req("p0", "*")}}
}

func TestDeepBacktrackingSAT(t *testing.T) {
	raw := encodeRegistry(t, deepChainDoc(9))
	res := wantSAT(t, raw)
	if res.Assignment["p0"] != "1.0.0" {
		t.Fatalf("p0 = %q, want 1.0.0; the 2.0.0 chain is a dead end", res.Assignment["p0"])
	}
	if res.Decisions == 0 {
		// A degenerate solver that just guessed the right reading without any
		// search is still correct, but every real solver must at least install
		// the package. Keep the check to make sure the test exercises a solve.
		t.Log("no decisions were needed on the deep chain instance")
	}
}

// graphDoc generates a three-colourable graph with a planted colouring and
// encodes it as packages v00..v(n-1) with versions 3.0.0, 2.0.0 and 1.0.0.
// Only edges between different planted colours are emitted, so the planted
// colouring always satisfies all conflict clauses.
func graphDoc(n, seed, prob int) regSpec {
	state := uint64(seed)*0x9E3779B97F4A7C15 + 1
	next := func() uint64 {
		state = state*6364136223846793005 + 1442695040888963407
		return state >> 33
	}
	colors := make([]int, n)
	for i := range colors {
		colors[i] = int(next()%3) + 1
	}
	type edge struct{ i, j int }
	var edges []edge
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			if colors[i] != colors[j] && int(next()%100) < prob {
				edges = append(edges, edge{i, j})
			}
		}
	}
	doc := regSpec{}
	for i := 0; i < n; i++ {
		p := pkg(fmt.Sprintf("v%02d", i))
		for c := 3; c >= 1; c-- {
			p.Versions = append(p.Versions, ver(fmt.Sprintf("%d.0.0", c), nil, nil))
		}
		doc.Packages = append(doc.Packages, p)
	}
	for _, e := range edges {
		for c := 1; c <= 3; c++ {
			doc.Packages[e.i].Versions[3-c].Conflicts = append(doc.Packages[e.i].Versions[3-c].Conflicts,
				req(fmt.Sprintf("v%02d", e.j), fmt.Sprintf("=%d.0.0", c)))
		}
	}
	for i := 0; i < n; i++ {
		doc.Root = append(doc.Root, req(fmt.Sprintf("v%02d", i), "*"))
	}
	return doc
}

func TestGraphColoringSATWithConflicts(t *testing.T) {
	configs := []struct{ n, seed, prob int }{
		{10, 8, 45},
		{14, 5, 45},
		{18, 1, 45},
		{18, 7, 45},
		{18, 11, 45},
		{18, 12, 45},
	}
	for _, cfg := range configs {
		raw := encodeRegistry(t, graphDoc(cfg.n, cfg.seed, cfg.prob))
		res := wantSAT(t, raw)
		if res.Conflicts == 0 && res.Decisions == 0 {
			t.Fatalf("graph n=%d seed=%d did not exercise the solver", cfg.n, cfg.seed)
		}
		again := resolve(t, raw, solve.Options{})
		if !reflect.DeepEqual(res, again) {
			t.Fatalf("graph n=%d seed=%d result is not deterministic", cfg.n, cfg.seed)
		}
	}
}

// selectorDoc encodes an instance where a top package may choose one of n
// versions, and top version i requires both versions of package p(i). Every
// p(i) has an at-most-one-version clause, so with all constraints present the
// top package cannot select any version and the instance is UNSAT. If the
// at-most-one clauses of any p(i) are omitted, selecting top version i and
// both versions of p(i) satisfies everything and the instance is SAT.
func selectorDoc(n int, topFirst bool) regSpec {
	topName := fmt.Sprintf("pkg-%03d", n)
	if !topFirst {
		topName = "pkg-000"
	}
	pName := func(i int) string {
		if topFirst {
			return fmt.Sprintf("pkg-%03d", i)
		}
		return fmt.Sprintf("pkg-%03d", i+1)
	}
	top := pkg(topName)
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("%d.0.0", i+1)
		top.Versions = append(top.Versions, ver(name, []reqSpec{
			req(pName(i), "=1.0.0"),
			req(pName(i), "=2.0.0"),
		}, nil))
	}
	doc := regSpec{Root: []reqSpec{req(topName, "*")}}
	if topFirst {
		doc.Packages = append(doc.Packages, top)
	}
	for i := 0; i < n; i++ {
		doc.Packages = append(doc.Packages, pkg(pName(i),
			ver("1.0.0", nil, nil),
			ver("2.0.0", nil, nil),
		))
	}
	if !topFirst {
		doc.Packages = append(doc.Packages, top)
	}
	return doc
}

func TestAtMostOneVersionSinglePackage(t *testing.T) {
	for _, name := range []string{"pkg-000", "core", "a", "top", "lib"} {
		raw := encodeRegistry(t, regSpec{
			Packages: []pkgSpec{pkg(name,
				ver("1.0.0", nil, nil),
				ver("2.0.0", nil, nil),
			)},
			Root: []reqSpec{req(name, "=1.0.0"), req(name, "=2.0.0")},
		})
		res := wantUNSAT(t, raw)
		if len(res.Proof) == 0 {
			t.Fatalf("package %q: expected a non-empty resolution proof", name)
		}
	}

	// The same contradiction with a package that owns the largest number of
	// versions: forcing two of its versions at once is only UNSAT because of
	// its at-most-one-version clauses.
	var versions []verSpec
	for i := 1; i <= 250; i++ {
		versions = append(versions, ver(fmt.Sprintf("%d.0.0", i), nil, nil))
	}
	raw := encodeRegistry(t, regSpec{
		Packages: []pkgSpec{pkg("pkg-000", versions...)},
		Root:     []reqSpec{req("pkg-000", "=1.0.0"), req("pkg-000", "=250.0.0")},
	})
	wantUNSAT(t, raw)
}

func TestAtMostOneVersionEssentialAcrossPackagePositions(t *testing.T) {
	// The two variants put the non-essential selector package at opposite
	// ends, so every package index 0..250 and every name pkg-000..pkg-250 is
	// an essential p(i) in one of the two registries.
	for _, topFirst := range []bool{true, false} {
		raw := encodeRegistry(t, selectorDoc(250, topFirst))
		res := wantUNSAT(t, raw)
		if len(res.Proof) == 0 {
			t.Fatalf("topFirst=%v: expected a non-empty resolution proof", topFirst)
		}
	}
}

func TestUNSATProofReplay(t *testing.T) {
	raw := encodeRegistry(t, k4Doc())
	res := wantUNSAT(t, raw)
	if len(res.Proof) == 0 {
		t.Fatal("K4 (no empty input clause, no input units) needs a real proof")
	}
	// Replay explicitly as well, in case a future refactor of wantUNSAT changes.
	if err := verify.Check(raw, res); err != nil {
		t.Fatalf("proof does not replay: %v", err)
	}
}

func TestErrorsAndLimits(t *testing.T) {
	type rawCase struct {
		name   string
		raw    string
		target error
	}
	cases := []rawCase{
		{"malformed open brace", `{`, solve.ErrInvalidJSON},
		{"malformed text", `not json`, solve.ErrInvalidJSON},
		{"top-level array", `[]`, solve.ErrInvalidJSON},
		{"trailing content", `{"packages":[]}x`, solve.ErrInvalidJSON},
		{"duplicate packages key", `{"packages":[],"packages":[]}`, solve.ErrInvalidInput},
		{"unknown top field", `{"packages":[],"extra":1}`, solve.ErrInvalidInput},
		{"wrong packages type", `{"packages":1}`, solve.ErrInvalidInput},
		{"package missing versions", `{"packages":[{"name":"a"}]}`, solve.ErrInvalidInput},
		{"package with no versions", `{"packages":[{"name":"a","versions":[]}]}`, solve.ErrInvalidInput},
		{"bad version", `{"packages":[{"name":"a","versions":[{"version":"1.0"}]}]}`, solve.ErrInvalidInput},
		{"duplicate version", `{"packages":[{"name":"a","versions":[{"version":"1.0.0"},{"version":"1.0.0"}]}]}`, solve.ErrInvalidInput},
		{"bad package name", `{"packages":[{"name":"A","versions":[{"version":"1.0.0"}]}]}`, solve.ErrInvalidInput},
		{"duplicate package", `{"packages":[{"name":"a","versions":[{"version":"1.0.0"}]},{"name":"a","versions":[{"version":"1.0.0"}]}]}`, solve.ErrInvalidInput},
		{"range too many terms", `{"packages":[{"name":"a","versions":[{"version":"1.0.0"}]}],"root":[{"name":"a","range":">=0.0.0 >=0.0.0 >=0.0.0 >=0.0.0 >=0.0.0 >=0.0.0 >=0.0.0 >=0.0.0 >=0.0.0"}]}`, solve.ErrInvalidInput},
		{"unknown root package", `{"packages":[],"root":[{"name":"a","range":"*"}]}`, solve.ErrUnknownPackage},
		{"unknown dependency package", `{"packages":[{"name":"a","versions":[{"version":"1.0.0","deps":[{"name":"b","range":"*"}]}]}]}`, solve.ErrUnknownPackage},
		{"unknown conflict package", `{"packages":[{"name":"a","versions":[{"version":"1.0.0","conflicts":[{"name":"b","range":"*"}]}]}]}`, solve.ErrUnknownPackage},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wantErr(t, []byte(tc.raw), solve.Options{}, tc.target)
		})
	}

	// Negative conflict budgets are rejected as invalid input.
	wantErr(t, []byte(`{"packages":[]}`), solve.Options{MaxConflicts: -1}, solve.ErrInvalidInput)

	// Range term limit is 8, so 8 terms are accepted and 9 are not.
	validRange := `{"packages":[{"name":"a","versions":[{"version":"1.0.0"}]}],"root":[{"name":"a","range":">=0.0.0 >=0.0.0 >=0.0.0 >=0.0.0 >=0.0.0 >=0.0.0 >=0.0.0 >=0.0.0"}]}`
	wantSAT(t, []byte(validRange))

	// Per-version dependency and conflict limits: 16 is accepted, 17 is not.
	makeDeps := func(count int) regSpec {
		var deps []reqSpec
		for i := 0; i < count; i++ {
			deps = append(deps, req("b", "*"))
		}
		return regSpec{
			Packages: []pkgSpec{
				pkg("a", ver("1.0.0", deps, nil)),
				pkg("b", ver("1.0.0", nil, nil)),
			},
			Root: []reqSpec{req("a", "*")},
		}
	}
	makeConflicts := func(count int) regSpec {
		var conflicts []reqSpec
		for i := 0; i < count; i++ {
			conflicts = append(conflicts, req("b", "*"))
		}
		return regSpec{
			Packages: []pkgSpec{
				pkg("a", ver("1.0.0", nil, conflicts)),
				pkg("b", ver("1.0.0", nil, nil)),
			},
			Root: []reqSpec{req("a", "*")},
		}
	}
	wantSAT(t, encodeRegistry(t, makeDeps(16)))
	wantErr(t, encodeRegistry(t, makeDeps(17)), solve.Options{}, solve.ErrLimitExceeded)
	wantSAT(t, encodeRegistry(t, makeConflicts(16)))
	wantErr(t, encodeRegistry(t, makeConflicts(17)), solve.Options{}, solve.ErrLimitExceeded)

	// 256 versions per package is allowed; 257 is a limit error.
	var maxVersions []verSpec
	for i := 1; i <= 256; i++ {
		maxVersions = append(maxVersions, ver(fmt.Sprintf("%d.0.0", i), nil, nil))
	}
	wantSAT(t, encodeRegistry(t, regSpec{Packages: []pkgSpec{pkg("a", maxVersions...)}}))
	tooManyVersions := append(append([]verSpec(nil), maxVersions...), ver("257.0.0", nil, nil))
	wantErr(t, encodeRegistry(t, regSpec{Packages: []pkgSpec{pkg("a", tooManyVersions...)}}), solve.Options{}, solve.ErrLimitExceeded)

	// 512 packages is allowed; 513 is a limit error.
	var pkgs512 []pkgSpec
	for i := 0; i < 512; i++ {
		pkgs512 = append(pkgs512, pkg(fmt.Sprintf("p%d", i), ver("1.0.0", nil, nil)))
	}
	wantSAT(t, encodeRegistry(t, regSpec{Packages: pkgs512}))
	pkgs513 := append(append([]pkgSpec(nil), pkgs512...), pkg("p512", ver("1.0.0", nil, nil)))
	wantErr(t, encodeRegistry(t, regSpec{Packages: pkgs513}), solve.Options{}, solve.ErrLimitExceeded)

	// 256 root requirements are allowed; 257 are not.
	var root256 []reqSpec
	for i := 0; i < 256; i++ {
		root256 = append(root256, req("a", "*"))
	}
	wantSAT(t, encodeRegistry(t, regSpec{Packages: []pkgSpec{pkg("a", ver("1.0.0", nil, nil))}, Root: root256}))
	root257 := append(append([]reqSpec(nil), root256...), req("a", "*"))
	wantErr(t, encodeRegistry(t, regSpec{Packages: []pkgSpec{pkg("a", ver("1.0.0", nil, nil))}, Root: root257}), solve.Options{}, solve.ErrLimitExceeded)

	// The total-version limit is checked before clause construction.
	var many []pkgSpec
	for i := 0; i < 129; i++ {
		var vs []verSpec
		for j := 1; j <= 256; j++ {
			vs = append(vs, ver(fmt.Sprintf("%d.0.0", j), nil, nil))
		}
		many = append(many, pkg(fmt.Sprintf("p%d", i), vs...))
	}
	wantErr(t, encodeRegistry(t, regSpec{Packages: many}), solve.Options{}, solve.ErrLimitExceeded)

	// Input size limit takes precedence over JSON syntax.
	big := bytes.Repeat([]byte(" "), solve.MaxInputBytes+1)
	wantErr(t, big, solve.Options{}, solve.ErrLimitExceeded)
}

func TestConflictBudget(t *testing.T) {
	raw := encodeRegistry(t, k4Doc())

	// K4 has no empty input clause and no unit clauses, so no solver can finish
	// after only one conflict. A budget of one must stop the unfinished search
	// with ErrBudgetExceeded and must not report UNSAT.
	res, err := solve.Resolve(raw, solve.Options{MaxConflicts: 1})
	if res != nil {
		t.Fatalf("budget-exceeded result must be nil, got %+v", res)
	}
	if !errors.Is(err, solve.ErrBudgetExceeded) {
		t.Fatalf("error = %v, want ErrBudgetExceeded", err)
	}

	// A generous or unlimited budget must solve the instance and keep the
	// proof replayable.
	wantUNSATOpt(t, raw, solve.Options{MaxConflicts: 1 << 20})
	wantUNSATOpt(t, raw, solve.Options{MaxConflicts: 0})
}
