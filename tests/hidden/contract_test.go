// Contract tests for the Rimepin public API. They are black-box tests: they
// import only the exported surface of internal/solve (plus the independent
// verifier and the deterministic generator) and compile unchanged against the
// starter and against any candidate solution.
package solve_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"rimepin/internal/registry"
	"rimepin/internal/solve"
	"rimepin/internal/verify"
)

type hReq struct {
	Name  string `json:"name"`
	Range string `json:"range"`
}

type hVer struct {
	Version   string `json:"version"`
	Deps      []hReq `json:"deps,omitempty"`
	Conflicts []hReq `json:"conflicts,omitempty"`
}

type hPkg struct {
	Name     string `json:"name"`
	Versions []hVer `json:"versions"`
}

type hDoc struct {
	Packages []hPkg `json:"packages"`
	Root     []hReq `json:"root,omitempty"`
}

func hjson(t *testing.T, d hDoc) []byte {
	t.Helper()
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatalf("marshal fixture: %v", err)
	}
	return b
}

func hsolve(t *testing.T, raw []byte) (*solve.Result, error) {
	t.Helper()
	res, err := solve.Resolve(raw, solve.Options{})
	if err == nil {
		if res == nil {
			t.Fatalf("nil result without error")
		}
		if verr := verify.Check(raw, res); verr != nil {
			t.Fatalf("independent verifier rejected the result: %v", verr)
		}
	} else if res != nil {
		t.Fatalf("error %v returned together with a non-nil result", err)
	}
	return res, err
}

func hexpect(t *testing.T, raw []byte, want solve.Status) *solve.Result {
	t.Helper()
	res, err := hsolve(t, raw)
	if err != nil {
		t.Fatalf("Resolve returned error %v, want status %s", err, want)
	}
	if res.Status != want {
		t.Fatalf("status = %s, want %s", res.Status, want)
	}
	return res
}

// ---------------------------------------------------------------- semantics

func TestHiddenEmptyRegistry(t *testing.T) {
	for _, raw := range [][]byte{[]byte(`{"packages":[],"root":[]}`), []byte(`{"packages":[]}`)} {
		res := hexpect(t, raw, solve.StatusSAT)
		if res.Assignment == nil || len(res.Assignment) != 0 {
			t.Fatalf("empty registry: assignment = %#v, want non-nil empty map", res.Assignment)
		}
	}
}

func TestHiddenRootRangeEndpoints(t *testing.T) {
	pkgs := []hPkg{{Name: "p", Versions: []hVer{{Version: "1.0.0"}, {Version: "1.2.0"}, {Version: "2.0.0"}, {Version: "3.0.0"}}}}
	cases := []struct {
		rng     string
		allowed []string
		exact   string
	}{
		{"=1.2.0", nil, "1.2.0"},
		{"<1.2.0", []string{"1.0.0"}, ""},
		{">=1.0.0 <2.0.0", []string{"1.0.0", "1.2.0"}, ""},
		{">1.2.0 <=2.0.0, <3.0.0", []string{"2.0.0"}, ""},
		{"*", []string{"1.0.0", "1.2.0", "2.0.0", "3.0.0"}, ""},
		{">=1.0.0, <=1.2.0", []string{"1.0.0", "1.2.0"}, ""},
	}
	for _, tc := range cases {
		raw := hjson(t, hDoc{Packages: pkgs, Root: []hReq{{Name: "p", Range: tc.rng}}})
		res := hexpect(t, raw, solve.StatusSAT)
		got := res.Assignment["p"]
		if tc.exact != "" && got != tc.exact {
			t.Fatalf("range %q: selected %q, want %q", tc.rng, got, tc.exact)
		}
		if tc.exact != "" {
			continue
		}
		ok := false
		for _, a := range tc.allowed {
			if got == a {
				ok = true
			}
		}
		if !ok {
			t.Fatalf("range %q: selected %q, allowed %v", tc.rng, got, tc.allowed)
		}
	}
}

func TestHiddenTransitiveDepsAndConflicts(t *testing.T) {
	// a -> b=1 -> c=1, root wants c>=2: unsatisfiable.
	unsat := hDoc{
		Packages: []hPkg{
			{Name: "a", Versions: []hVer{{Version: "1.0.0", Deps: []hReq{{"b", ">=1.0.0"}}}}},
			{Name: "b", Versions: []hVer{{Version: "1.0.0", Deps: []hReq{{"c", "=1.0.0"}}}}},
			{Name: "c", Versions: []hVer{{Version: "1.0.0"}, {Version: "2.0.0"}}},
		},
		Root: []hReq{{"a", "*"}, {"c", ">=2.0.0"}},
	}
	hexpect(t, hjson(t, unsat), solve.StatusUNSAT)

	// Same shape with a second b version that chains to c=2: satisfiable.
	sat := hDoc{
		Packages: []hPkg{
			{Name: "a", Versions: []hVer{{Version: "1.0.0", Deps: []hReq{{"b", ">=1.0.0"}}}}},
			{Name: "b", Versions: []hVer{
				{Version: "1.0.0", Deps: []hReq{{"c", "=1.0.0"}}},
				{Version: "2.0.0", Deps: []hReq{{"c", "=2.0.0"}}},
			}},
			{Name: "c", Versions: []hVer{{Version: "1.0.0"}, {Version: "2.0.0"}}},
		},
		Root: []hReq{{"a", "*"}, {"c", ">=2.0.0"}},
	}
	res := hexpect(t, hjson(t, sat), solve.StatusSAT)
	if res.Assignment["a"] != "1.0.0" || res.Assignment["b"] != "2.0.0" || res.Assignment["c"] != "2.0.0" {
		t.Fatalf("unexpected assignment %v", res.Assignment)
	}
}

func TestHiddenNoMatchingVersions(t *testing.T) {
	// Root range matches nothing.
	hexpect(t, hjson(t, hDoc{Packages: []hPkg{{Name: "a", Versions: []hVer{{Version: "1.0.0"}}}}, Root: []hReq{{"a", ">=2.0.0"}}}), solve.StatusUNSAT)
	// Selected version depends on a range that matches nothing.
	hexpect(t, hjson(t, hDoc{
		Packages: []hPkg{
			{Name: "a", Versions: []hVer{{Version: "1.0.0", Deps: []hReq{{"b", ">5.0.0"}}}}},
			{Name: "b", Versions: []hVer{{Version: "1.0.0"}}},
		}, Root: []hReq{{"a", "*"}},
	}), solve.StatusUNSAT)
	// A version that conflicts with itself cannot be selected.
	hexpect(t, hjson(t, hDoc{
		Packages: []hPkg{{Name: "a", Versions: []hVer{{Version: "1.0.0", Conflicts: []hReq{{"a", "=1.0.0"}}}}}},
		Root:     []hReq{{"a", "*"}},
	}), solve.StatusUNSAT)
	// A conflict with another version of the same package is harmless.
	res := hexpect(t, hjson(t, hDoc{
		Packages: []hPkg{{Name: "a", Versions: []hVer{{Version: "1.0.0", Conflicts: []hReq{{"a", "=2.0.0"}}}, {Version: "2.0.0"}}}},
		Root:     []hReq{{"a", ">=1.0.0"}},
	}), solve.StatusSAT)
	if res.Assignment["a"] != "2.0.0" && res.Assignment["a"] != "1.0.0" {
		t.Fatalf("bad assignment %v", res.Assignment)
	}
}

func TestHiddenAtMostOneVersion(t *testing.T) {
	// need@1 requires both app=1.0.0 and app=2.0.0, while the root allows any
	// app version. The only way the dependencies could be satisfied is to
	// install two versions of app at once; the at-most-one clauses forbid it.
	// No negative root unit clause rules either version out, so those clauses
	// are essential for this instance to be UNSAT.
	pkgs := []hPkg{
		{Name: "need", Versions: []hVer{{Version: "1.0.0", Deps: []hReq{{"app", "=1.0.0"}, {"app", "=2.0.0"}}}}},
		{Name: "app", Versions: []hVer{{Version: "1.0.0"}, {Version: "2.0.0"}}},
	}
	hexpect(t, hjson(t, hDoc{Packages: pkgs, Root: []hReq{{"need", "=1.0.0"}, {"app", ">=1.0.0"}}}), solve.StatusUNSAT)
	// Two root requirements that pin different versions are also unsatisfiable.
	hexpect(t, hjson(t, hDoc{Packages: pkgs, Root: []hReq{{"app", "=1.0.0"}, {"app", "=2.0.0"}}}), solve.StatusUNSAT)
	// Allowing both versions of app keeps the same registry satisfiable.
	hexpect(t, hjson(t, hDoc{Packages: pkgs, Root: []hReq{{"app", ">=1.0.0"}}}), solve.StatusSAT)
}

// buildChain creates p0..pn-1 with versions 1.0.0 and 2.0.0. Version 2 of pi
// requires version 2 of p(i+1); the root pins the last package to 1.0.0, so the
// search must abandon the highest candidates and fall back to version 1.0.0
// everywhere. The instance is satisfiable but needs deep backtracking.
func buildChain(n int) hDoc {
	doc := hDoc{}
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("p%02d", i)
		hi := hVer{Version: "2.0.0"}
		if i+1 < n {
			hi.Deps = []hReq{{fmt.Sprintf("p%02d", i+1), "=2.0.0"}}
		}
		lo := hVer{Version: "1.0.0"}
		if i+1 < n {
			lo.Deps = []hReq{{fmt.Sprintf("p%02d", i+1), ">=1.0.0"}}
		}
		doc.Packages = append(doc.Packages, hPkg{Name: name, Versions: []hVer{lo, hi}})
	}
	doc.Root = []hReq{{"p00", ">=1.0.0"}, {fmt.Sprintf("p%02d", n-1), "=1.0.0"}}
	return doc
}

func TestHiddenBacktrackingChain(t *testing.T) {
	raw := hjson(t, buildChain(8))
	res := hexpect(t, raw, solve.StatusSAT)
	for i := 0; i < 8; i++ {
		name := fmt.Sprintf("p%02d", i)
		if res.Assignment[name] != "1.0.0" {
			t.Fatalf("%s = %q, want 1.0.0 (assignment %v)", name, res.Assignment[name], res.Assignment)
		}
	}
}

// buildK4 encodes the fact that K4 is not 3-colourable as a registry: each of
// four packages is a vertex with three versions (one per colour) and any two
// vertices conflict on equal versions.
func buildK4() hDoc {
	vers := []string{"1.0.0", "1.1.0", "1.2.0"}
	doc := hDoc{}
	for i := 0; i < 4; i++ {
		p := hPkg{Name: fmt.Sprintf("v%d", i)}
		for _, v := range vers {
			hv := hVer{Version: v}
			for j := 0; j < 4; j++ {
				if j == i {
					continue
				}
				hv.Conflicts = append(hv.Conflicts, hReq{fmt.Sprintf("v%d", j), "=" + v})
			}
			p.Versions = append(p.Versions, hv)
		}
		doc.Packages = append(doc.Packages, p)
		doc.Root = append(doc.Root, hReq{fmt.Sprintf("v%d", i), ">=1.0.0"})
	}
	return doc
}

func TestHiddenK4UnsatWithProof(t *testing.T) {
	raw := hjson(t, buildK4())
	res := hexpect(t, raw, solve.StatusUNSAT)
	if len(res.Proof) == 0 {
		t.Fatalf("UNSAT result carries an empty proof")
	}
	// The last step must derive the empty clause.
	last := res.Proof[len(res.Proof)-1]
	if len(last.Conclusion) != 0 {
		t.Fatalf("last proof step concludes %v, want the empty clause", last.Conclusion)
	}
}

func TestHiddenDeterminism(t *testing.T) {
	satRaw := hjson(t, buildChain(7))
	unsatRaw := hjson(t, buildK4())
	for _, raw := range [][]byte{satRaw, unsatRaw} {
		a, err := solve.Resolve(raw, solve.Options{})
		if err != nil {
			t.Fatalf("first Resolve: %v", err)
		}
		b, err := solve.Resolve(raw, solve.Options{})
		if err != nil {
			t.Fatalf("second Resolve: %v", err)
		}
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("Resolve is not deterministic: %#v vs %#v", a, b)
		}
	}
}

// -------------------------------------------------------- generated fresh data

func freshParams() registry.Params {
	return registry.Params{Packages: 180, Vars: 18, EdgeProb: 0.45, MinVer: 32, MaxVer: 128}
}

func TestHiddenFreshSeeds(t *testing.T) {
	cases := []struct {
		id   string
		seed int64
		kind string
	}{
		{"fresh-sat-a", 880101, "sat"},
		{"fresh-sat-b", 880102, "sat"},
		{"fresh-unsat-a", 881101, "unsat"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.id, func(t *testing.T) {
			raw, sat, err := registry.Generate(freshParams(), registry.SeedSpec{ID: tc.id, Kind: tc.kind, Seed: tc.seed})
			if err != nil {
				t.Fatalf("generator refused a fresh seed: %v", err)
			}
			if sat != (tc.kind == "sat") {
				t.Fatalf("generator classification mismatch")
			}
			want := solve.StatusUNSAT
			if sat {
				want = solve.StatusSAT
			}
			res := hexpect(t, raw, want)
			if sat {
				if len(res.Assignment) == 0 {
					t.Fatalf("SAT on generated instance without an assignment")
				}
			} else if len(res.Proof) == 0 {
				t.Fatalf("UNSAT on generated instance without a proof")
			}
		})
	}
}

func TestHiddenBudgetExceeded(t *testing.T) {
	raw, _, err := registry.Generate(freshParams(), registry.SeedSpec{ID: "budget-unsat", Kind: "unsat", Seed: 881102})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	res, err := solve.Resolve(raw, solve.Options{MaxConflicts: 1})
	if !errors.Is(err, solve.ErrBudgetExceeded) {
		t.Fatalf("MaxConflicts=1 on a hard UNSAT instance: err = %v, want ErrBudgetExceeded (res=%v)", err, res)
	}
	if res != nil {
		t.Fatalf("budget exhaustion returned a result")
	}
	if _, err := solve.Resolve([]byte(`{"packages":[],"root":[]}`), solve.Options{MaxConflicts: -1}); !errors.Is(err, solve.ErrInvalidInput) {
		t.Fatalf("negative MaxConflicts: err = %v, want ErrInvalidInput", err)
	}
}

// -------------------------------------------------------------------- errors

type errCase struct {
	name string
	raw  string
	want error
}

func TestHiddenErrorClassification(t *testing.T) {
	validPkg := `{"name":"a","versions":[{"version":"1.0.0"}]}`
	cases := []errCase{
		{"truncated", `{"packages":[]`, solve.ErrInvalidJSON},
		{"trailing", `{"packages":[]} x`, solve.ErrInvalidJSON},
		{"top-level-array", `[]`, solve.ErrInvalidJSON},
		{"bad-escape", `{"packages":[{"name":"a\u00zz","versions":[]}]}`, solve.ErrInvalidJSON},
		{"missing-packages", `{"root":[]}`, solve.ErrInvalidInput},
		{"duplicate-packages-key", `{"packages":[],"packages":[]}`, solve.ErrInvalidInput},
		{"unknown-top-field", `{"packages":[],"other":1}`, solve.ErrInvalidInput},
		{"root-not-array", `{"packages":[],"root":null}`, solve.ErrInvalidInput},
		{"package-not-object", `{"packages":[1]}`, solve.ErrInvalidInput},
		{"package-no-versions", `{"packages":[{"name":"a","versions":[]}]}`, solve.ErrInvalidInput},
		{"package-no-name", `{"packages":[{"versions":[{"version":"1.0.0"}]}]}`, solve.ErrInvalidInput},
		{"package-unknown-field", `{"packages":[{"name":"a","versions":[{"version":"1.0.0"}],"x":1}]}`, solve.ErrInvalidInput},
		{"version-no-version", `{"packages":[{"name":"a","versions":[{"deps":[]}]}]}`, solve.ErrInvalidInput},
		{"version-unknown-field", `{"packages":[{"name":"a","versions":[{"version":"1.0.0","x":1}]}]}`, solve.ErrInvalidInput},
		{"requirement-missing-range", `{"packages":[` + validPkg + `],"root":[{"name":"a"}]}`, solve.ErrInvalidInput},
		{"requirement-unknown-field", `{"packages":[` + validPkg + `],"root":[{"name":"a","range":"*","x":1}]}`, solve.ErrInvalidInput},
		{"requirement-name-number", `{"packages":[` + validPkg + `],"root":[{"name":7,"range":"*"}]}`, solve.ErrInvalidInput},
		{"duplicate-package", `{"packages":[` + validPkg + `,` + validPkg + `]}`, solve.ErrInvalidInput},
		{"duplicate-version", `{"packages":[{"name":"a","versions":[{"version":"1.0.0"},{"version":"1.0.0"}]}]}`, solve.ErrInvalidInput},
		{"bad-name-upper", `{"packages":[{"name":"A","versions":[{"version":"1.0.0"}]}]}`, solve.ErrInvalidInput},
		{"bad-name-leading-dash", `{"packages":[{"name":"-a","versions":[{"version":"1.0.0"}]}]}`, solve.ErrInvalidInput},
		{"bad-name-long", `{"packages":[{"name":"` + strings.Repeat("a", 65) + `","versions":[{"version":"1.0.0"}]}]}`, solve.ErrInvalidInput},
		{"bad-version-short", `{"packages":[{"name":"a","versions":[{"version":"1.0"}]}]}`, solve.ErrInvalidInput},
		{"bad-version-extra", `{"packages":[{"name":"a","versions":[{"version":"1.0.0.0extra"}]}]}`, solve.ErrInvalidInput},
		{"bad-version-leading-zero", `{"packages":[{"name":"a","versions":[{"version":"01.0.0"}]}]}`, solve.ErrInvalidInput},
		{"bad-version-suffix", `{"packages":[{"name":"a","versions":[{"version":"1.0.0-rc1"}]}]}`, solve.ErrInvalidInput},
		{"bad-range-empty", `{"packages":[` + validPkg + `],"root":[{"name":"a","range":""}]}`, solve.ErrInvalidInput},
		{"bad-range-operator", `{"packages":[` + validPkg + `],"root":[{"name":"a","range":"~1.0.0"}]}`, solve.ErrInvalidInput},
		{"bad-range-or", `{"packages":[` + validPkg + `],"root":[{"name":"a","range":">=1.0.0 || <2.0.0"}]}`, solve.ErrInvalidInput},
		{"bad-range-space", `{"packages":[` + validPkg + `],"root":[{"name":"a","range":">= 1.0.0"}]}`, solve.ErrInvalidInput},
		{"unknown-root-package", `{"packages":[` + validPkg + `],"root":[{"name":"b","range":"*"}]}`, solve.ErrUnknownPackage},
		{"unknown-dep-package", `{"packages":[{"name":"a","versions":[{"version":"1.0.0","deps":[{"name":"b","range":"*"}]}]}]}`, solve.ErrUnknownPackage},
		{"unknown-conflict-package", `{"packages":[{"name":"a","versions":[{"version":"1.0.0","conflicts":[{"name":"b","range":"*"}]}]}]}`, solve.ErrUnknownPackage},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			res, err := solve.Resolve([]byte(tc.raw), solve.Options{})
			if err == nil {
				t.Fatalf("expected %v, got nil error (result %#v)", tc.want, res)
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want errors.Is(_, %v)", err, tc.want)
			}
			if res != nil {
				t.Fatalf("error path returned a non-nil result")
			}
		})
	}
}

func TestHiddenLimits(t *testing.T) {
	t.Run("input-bytes", func(t *testing.T) {
		raw := bytes.Repeat([]byte(" "), solve.MaxInputBytes+1)
		if _, err := solve.Resolve(raw, solve.Options{}); !errors.Is(err, solve.ErrLimitExceeded) {
			t.Fatalf("oversized input: err = %v, want ErrLimitExceeded", err)
		}
	})
	t.Run("packages", func(t *testing.T) {
		var sb strings.Builder
		sb.WriteString(`{"packages":[`)
		for i := 0; i <= solve.MaxPackages; i++ {
			if i > 0 {
				sb.WriteByte(44)
			}
			fmt.Fprintf(&sb, `{"name":"p%03d","versions":[{"version":"1.0.0"}]}`, i)
		}
		sb.WriteString(`]}`)
		if _, err := solve.Resolve([]byte(sb.String()), solve.Options{}); !errors.Is(err, solve.ErrLimitExceeded) {
			t.Fatalf("too many packages: err = %v, want ErrLimitExceeded", err)
		}
	})
	t.Run("versions-per-package", func(t *testing.T) {
		var sb strings.Builder
		sb.WriteString(`{"packages":[{"name":"a","versions":[`)
		for i := 0; i <= solve.MaxVersionsPerPackage; i++ {
			if i > 0 {
				sb.WriteByte(44)
			}
			fmt.Fprintf(&sb, `{"version":"%d.0.0"}`, i+1)
		}
		sb.WriteString(`]}]}`)
		if _, err := solve.Resolve([]byte(sb.String()), solve.Options{}); !errors.Is(err, solve.ErrLimitExceeded) {
			t.Fatalf("too many versions in one package: err = %v, want ErrLimitExceeded", err)
		}
	})
	t.Run("total-versions", func(t *testing.T) {
		nPkgs := solve.MaxTotalVersions/solve.MaxVersionsPerPackage + 1
		var sb strings.Builder
		sb.WriteString(`{"packages":[`)
		for p := 0; p < nPkgs; p++ {
			if p > 0 {
				sb.WriteByte(44)
			}
			fmt.Fprintf(&sb, `{"name":"p%03d","versions":[`, p)
			for v := 0; v < solve.MaxVersionsPerPackage; v++ {
				if v > 0 {
					sb.WriteByte(44)
				}
				fmt.Fprintf(&sb, `{"version":"%d.0.0"}`, v+1)
			}
			sb.WriteString(`]}`)
		}
		sb.WriteString(`]}`)
		if _, err := solve.Resolve([]byte(sb.String()), solve.Options{}); !errors.Is(err, solve.ErrLimitExceeded) {
			t.Fatalf("too many total versions: err = %v, want ErrLimitExceeded", err)
		}
	})
	t.Run("root-requirements", func(t *testing.T) {
		var sb strings.Builder
		sb.WriteString(`{"packages":[{"name":"a","versions":[{"version":"1.0.0"}]}],"root":[`)
		for i := 0; i <= solve.MaxRootRequirements; i++ {
			if i > 0 {
				sb.WriteByte(44)
			}
			sb.WriteString(`{"name":"a","range":"*"}`)
		}
		sb.WriteString(`]}`)
		if _, err := solve.Resolve([]byte(sb.String()), solve.Options{}); !errors.Is(err, solve.ErrLimitExceeded) {
			t.Fatalf("too many root requirements: err = %v, want ErrLimitExceeded", err)
		}
	})
	t.Run("deps-per-version", func(t *testing.T) {
		var sb strings.Builder
		sb.WriteString(`{"packages":[{"name":"b","versions":[{"version":"1.0.0"}]},{"name":"a","versions":[{"version":"1.0.0","deps":[`)
		for i := 0; i <= solve.MaxDepsPerVersion; i++ {
			if i > 0 {
				sb.WriteByte(44)
			}
			sb.WriteString(`{"name":"b","range":"*"}`)
		}
		sb.WriteString(`]}]}]}`)
		if _, err := solve.Resolve([]byte(sb.String()), solve.Options{}); !errors.Is(err, solve.ErrLimitExceeded) {
			t.Fatalf("too many deps: err = %v, want ErrLimitExceeded", err)
		}
	})
	t.Run("conflicts-per-version", func(t *testing.T) {
		var sb strings.Builder
		sb.WriteString(`{"packages":[{"name":"b","versions":[{"version":"1.0.0"}]},{"name":"a","versions":[{"version":"1.0.0","conflicts":[`)
		for i := 0; i <= solve.MaxConflictsPerVersion; i++ {
			if i > 0 {
				sb.WriteByte(44)
			}
			sb.WriteString(`{"name":"b","range":"*"}`)
		}
		sb.WriteString(`]}]}]}`)
		if _, err := solve.Resolve([]byte(sb.String()), solve.Options{}); !errors.Is(err, solve.ErrLimitExceeded) {
			t.Fatalf("too many conflicts: err = %v, want ErrLimitExceeded", err)
		}
	})
}

func TestHiddenPanicFreeOnGarbage(t *testing.T) {
	inputs := [][]byte{nil, []byte(""), []byte("{"), []byte("null"), []byte(`{"packages":[{"name":"a","versions":[{"version":"1.0.0","deps":[`), {0xff, 0xfe, 0x00}}
	for i, raw := range inputs {
		res, err := solve.Resolve(raw, solve.Options{})
		if err == nil || res != nil {
			t.Fatalf("garbage input %d: res=%v err=%v, want non-nil error and nil result", i, res, err)
		}
	}
}
