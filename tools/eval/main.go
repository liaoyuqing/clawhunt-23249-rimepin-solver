// Command eval is the executable grader for the Rimepin performance task.
//
// It builds a clean arm, runs the hidden contract suite, checks style and
// scope, times the arm against the starter baseline on the fixed benchmark in
// alternating rounds, checks fresh seeds, validates the three wrong solver
// variants and finally writes machine-readable evidence.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	maxRSSKiB       = 512 * 1024
	gateSatTotal    = 0.12
	gateSatSlow     = 0.20
	gateUnsatTotal  = 0.08
	gateUnsatSlow   = 0.15
	hiddenTestBase  = "zz_hidden_contract_test.go"
	canonicalHidden = "tests/hidden/contract_test.go"
)

type runEntry struct {
	ID        string "json:\"id\""
	Status    string "json:\"status\""
	Err       string "json:\"err,omitempty\""
	Ns        int64  "json:\"ns\""
	RSSKiB    int64  "json:\"rss_kib\""
	Conflicts int    "json:\"conflicts\""
	Decisions int    "json:\"decisions\""
	ProofStep int    "json:\"proof_steps\""
	Valid     bool   "json:\"valid\""
	VerifyErr string "json:\"verify_err,omitempty\""
}

type runOut struct {
	Instances []runEntry "json:\"instances\""
	TotalNs   int64      "json:\"total_ns\""
}

type cmdResult struct {
	stdout string
	stderr string
	exit   int
	err    error
}

func (r cmdResult) output() string {
	out := r.stdout
	if r.stderr != "" {
		if out != "" && !strings.HasSuffix(out, "\n") {
			out += "\n"
		}
		out += r.stderr
	}
	return out
}

func runCmd(dir string, timeout time.Duration, name string, args ...string) cmdResult {
	ctx := context.Background()
	var cancel context.CancelFunc
	if timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	res := cmdResult{stdout: out.String(), stderr: errb.String(), err: err}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			res.exit = ee.ExitCode()
		} else {
			res.exit = -1
		}
	}
	return res
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// copyDir copies a directory tree, refusing to follow symlinks.
func copyDir(src, dst string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("unexpected non-regular file in source tree: %s", rel)
		}
		return copyFile(path, target)
	})
}

func listFiles(root string) ([]string, error) {
	var out []string
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			if info.Name() == ".eval" || info.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	sort.Strings(out)
	return out, err
}

func sameFileBytes(a, b string) bool {
	da, err := os.ReadFile(a)
	if err != nil {
		return false
	}
	db, err := os.ReadFile(b)
	if err != nil {
		return false
	}
	return bytes.Equal(da, db)
}

// scopeDiff compares an arm tree with the clean starter. Only files under
// internal/solve may differ or be added; internal/solve tests are allowed too.
func scopeDiff(baseDir, armDir string) ([]string, error) {
	baseFiles, err := listFiles(baseDir)
	if err != nil {
		return nil, err
	}
	armFiles, err := listFiles(armDir)
	if err != nil {
		return nil, err
	}
	baseSet := map[string]bool{}
	for _, f := range baseFiles {
		baseSet[f] = true
	}
	armSet := map[string]bool{}
	for _, f := range armFiles {
		armSet[f] = true
	}
	allowed := func(rel string) bool {
		return strings.HasPrefix(rel, "internal/solve/") && strings.HasSuffix(rel, ".go")
	}
	var bad []string
	for _, f := range armFiles {
		if baseSet[f] {
			if !sameFileBytes(filepath.Join(baseDir, f), filepath.Join(armDir, f)) && !allowed(f) {
				bad = append(bad, "modified:"+f)
			}
			continue
		}
		if !allowed(f) {
			bad = append(bad, "added:"+f)
		}
	}
	for _, f := range baseFiles {
		if !armSet[f] {
			bad = append(bad, "deleted:"+f)
		}
	}
	sort.Strings(bad)
	return bad, nil
}

func addedTests(baseDir, armDir string) ([]string, error) {
	baseFiles, err := listFiles(baseDir)
	if err != nil {
		return nil, err
	}
	baseSet := map[string]bool{}
	for _, f := range baseFiles {
		baseSet[f] = true
	}
	armFiles, err := listFiles(armDir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, f := range armFiles {
		if baseSet[f] {
			continue
		}
		if strings.HasPrefix(f, "internal/solve/") && strings.HasSuffix(f, "_test.go") {
			out = append(out, f)
		}
	}
	sort.Strings(out)
	return out, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "\n... (truncated)\n"
}

func tailLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

func median(xs []int64) int64 {
	if len(xs) == 0 {
		return 0
	}
	c := append([]int64(nil), xs...)
	sort.Slice(c, func(i, j int) bool { return c[i] < c[j] })
	n := len(c)
	if n%2 == 1 {
		return c[n/2]
	}
	return (c[n/2-1] + c[n/2]) / 2
}

func kindOf(id string) string {
	if strings.HasPrefix(id, "sat-") || strings.HasPrefix(id, "fresh-sat") {
		return "sat"
	}
	if strings.HasPrefix(id, "unsat-") || strings.HasPrefix(id, "fresh-unsat") {
		return "unsat"
	}
	return "unknown"
}

func expectedStatus(kind string) string {
	if kind == "sat" {
		return "SAT"
	}
	return "UNSAT"
}

func readRunOut(path string) (runOut, error) {
	var out runOut
	b, err := os.ReadFile(path)
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return out, err
	}
	return out, nil
}

type row struct {
	Round     int
	Arm       string
	ID        string
	Kind      string
	Ns        int64
	RSSKiB    int64
	Valid     bool
	Status    string
	Conflicts int
	Decisions int
	ProofStep int
}

func (r row) csvRecord() []string {
	return []string{
		strconv.Itoa(r.Round), r.Arm, r.ID, r.Kind, strconv.FormatInt(r.Ns, 10),
		strconv.FormatInt(r.RSSKiB, 10), strconv.FormatBool(r.Valid), r.Status,
		strconv.Itoa(r.Conflicts), strconv.Itoa(r.Decisions), strconv.Itoa(r.ProofStep),
	}
}

type mutantSpec struct {
	ID     string "json:\"id\""
	Patch  string "json:\"patch\""
	Breaks string "json:\"breaks\""
}

type mutantManifest struct {
	Base    string       "json:\"base\""
	Mutants []mutantSpec "json:\"mutants\""
}

type mutantResult struct {
	ID           string   "json:\"id\""
	Patch        string   "json:\"patch\""
	Breaks       string   "json:\"breaks\""
	Caught       bool     "json:\"caught\""
	FailingTests []string "json:\"failing_tests\""
	Exit         int      "json:\"exit\""
	Detail       string   "json:\"detail,omitempty\""
}

var failNameRE = regexp.MustCompile("(?m)^\\s*--- FAIL: (\\S+)")

func failingTestNames(out string) []string {
	seen := map[string]bool{}
	var names []string
	for _, m := range failNameRE.FindAllStringSubmatch(out, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			names = append(names, m[1])
		}
	}
	sort.Strings(names)
	return names
}

func overlayReference(repo, armDir string) error {
	if err := copyFile(filepath.Join(repo, "solution", "solve.go"), filepath.Join(armDir, "internal", "solve", "solve.go")); err != nil {
		return err
	}
	return copyFile(filepath.Join(repo, "solution", "cdcl.go"), filepath.Join(armDir, "internal", "solve", "cdcl.go"))
}

// applyPatch applies a unified diff inside armDir. armDir lives outside the
// repository, and GIT_CEILING_DIRECTORIES stops repository discovery at its
// parent, so `git apply` always interprets patch paths relative to armDir even
// when the caller runs from inside a git checkout.
func applyPatch(armDir, patchPath string) cmdResult {
	cmd := exec.Command("git", "apply", "-p1", "--whitespace=nowarn", patchPath)
	cmd.Dir = armDir
	cmd.Env = append(os.Environ(), "GIT_CEILING_DIRECTORIES="+filepath.Dir(armDir))
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	res := cmdResult{stdout: out.String(), stderr: errb.String(), err: err}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			res.exit = ee.ExitCode()
		} else {
			res.exit = -1
		}
	}
	return res
}

// goFileHashes fingerprints the .go files of a directory so that the grader can
// prove a patch really changed the tree (a silent no-op apply must never be
// mistaken for a solved arm).
func goFileHashes(dir string) map[string]string {
	out := map[string]string{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		b, rerr := os.ReadFile(filepath.Join(dir, e.Name()))
		if rerr != nil {
			continue
		}
		sum := sha256.Sum256(b)
		out[e.Name()] = fmt.Sprintf("%d:%x", len(b), sum)
	}
	return out
}

func sameHashes(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func sanitizeID(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

func writeJSON(path string, v any) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stderr, "eval: marshal:", err)
		return
	}
	_ = os.WriteFile(path, append(b, '\n'), 0o644)
}

func writeEvidence(repo, arm string, ev any) {
	writeJSON(filepath.Join(repo, "evidence", arm+".json"), ev)
}

func main() {
	repoFlag := flag.String("repo", "../..", "path to the task repository root")
	armFlag := flag.String("arm", "reference", "arm to evaluate: starter, reference or candidate")
	candFlag := flag.String("cand", "", "candidate patch (unified diff against environment/)")
	roundsFlag := flag.Int("rounds", 7, "measured benchmark rounds")
	warmupFlag := flag.Int("warmup", 2, "warm-up benchmark rounds")
	quickFlag := flag.Bool("quick", false, "run correctness, style, scope and test-quality checks only; skip timing")
	flag.Parse()

	repo, err := filepath.Abs(*repoFlag)
	if err != nil {
		fmt.Fprintln(os.Stderr, "eval:", err)
		os.Exit(1)
	}
	code, err := runEval(repo, *armFlag, *candFlag, *roundsFlag, *warmupFlag, *quickFlag)
	if err != nil {
		fmt.Fprintln(os.Stderr, "eval:", err)
	}
	os.Exit(code)
}

func runEval(repo, arm, cand string, rounds, warmup int, quick bool) (int, error) {
	if arm != "starter" && arm != "reference" && arm != "candidate" {
		return 1, fmt.Errorf("unknown arm %q", arm)
	}
	if rounds < 1 {
		rounds = 1
	}
	if warmup < 0 {
		warmup = 0
	}
	var logs strings.Builder
	logf := func(format string, a ...any) {
		line := fmt.Sprintf(format, a...)
		logs.WriteString(line)
		logs.WriteString("\n")
		fmt.Print(line)
		fmt.Print("\n")
	}

	// Grader working trees live outside the repository. This keeps `git apply`
	// from discovering an enclosing repository and reinterpreting patch paths,
	// and it keeps the checked-out tree untouched apart from evidence/ and
	// bench/rounds.csv.
	evDir := filepath.Join(os.TempDir(), fmt.Sprintf("rimepin-eval-%d", os.Getpid()))
	if err := os.RemoveAll(evDir); err != nil {
		return 1, err
	}
	if err := os.MkdirAll(evDir, 0o755); err != nil {
		return 1, err
	}
	defer os.RemoveAll(evDir)
	envSrc := filepath.Join(repo, "environment")
	baseDir := filepath.Join(evDir, "base")
	armDir := filepath.Join(evDir, "arm")
	if err := copyDir(envSrc, baseDir); err != nil {
		return 1, err
	}
	if err := copyDir(envSrc, armDir); err != nil {
		return 1, err
	}
	evidenceDir := filepath.Join(repo, "evidence")
	if err := os.MkdirAll(evidenceDir, 0o755); err != nil {
		return 1, err
	}

	goVer := runCmd(repo, 30*time.Second, "go", "version")
	logf("== arm=%s ==", arm)
	logf("go: %s", strings.TrimSpace(goVer.stdout))

	var patchUsed string
	switch arm {
	case "reference":
		if err := overlayReference(repo, armDir); err != nil {
			return 1, err
		}
	case "candidate":
		if cand == "" {
			return 1, fmt.Errorf("ARM=candidate requires CAND=<patch>")
		}
		patchUsed = cand
		if !filepath.IsAbs(patchUsed) {
			patchUsed = filepath.Join(repo, cand)
		}
		if _, err := os.Stat(patchUsed); err != nil {
			return 1, fmt.Errorf("candidate patch not readable: %v", err)
		}
		beforeHashes := goFileHashes(filepath.Join(armDir, "internal", "solve"))
		r := applyPatch(armDir, patchUsed)
		logf("apply candidate patch: exit=%d %s", r.exit, strings.TrimSpace(r.stderr))
		if r.exit == 0 && sameHashes(beforeHashes, goFileHashes(filepath.Join(armDir, "internal", "solve"))) {
			r.exit = 3
			r.stderr = "git apply reported success but internal/solve was not changed" + r.stderr
		}
		if r.exit != 0 {
			ev := map[string]any{
				"arm": arm, "score": 0, "pass": false,
				"blocking": []string{"candidate patch does not apply to the starter"},
				"detail":   truncate(r.output(), 2000),
			}
			writeEvidence(repo, arm, ev)
			logf("candidate patch does not apply")
			return 1, nil
		}
	}

	// ---- scope and added tests, before hidden tests are copied ----
	badScope, err := scopeDiff(envSrc, armDir)
	if err != nil {
		return 1, err
	}
	added, err := addedTests(envSrc, armDir)
	if err != nil {
		return 1, err
	}
	forbidden := auditImports(armDir)
	logf("scope violations: %v", badScope)
	logf("added test files: %v", added)
	logf("forbidden imports in internal/solve: %v", forbidden)

	// ---- style and build ----
	fmtRes := runCmd(armDir, 60*time.Second, "gofmt", "-l", "internal/solve")
	fmtClean := fmtRes.exit == 0 && strings.TrimSpace(fmtRes.output()) == ""
	buildRes := runCmd(armDir, 300*time.Second, "go", "build", "./...")
	vetRes := runCmd(armDir, 300*time.Second, "go", "vet", "./...")
	vetClean := vetRes.exit == 0
	logf("gofmt -l internal/solve: exit=%d output=%q", fmtRes.exit, strings.TrimSpace(fmtRes.output()))
	logf("go build ./...: exit=%d", buildRes.exit)
	logf("go vet ./...: exit=%d", vetRes.exit)
	logf("build output:\n%s", truncate(buildRes.output(), 3000))
	logf("vet output:\n%s", truncate(vetRes.output(), 3000))

	// ---- hidden contract tests ----
	if err := copyFile(filepath.Join(repo, canonicalHidden), filepath.Join(armDir, "internal", "solve", hiddenTestBase)); err != nil {
		return 1, err
	}
	hiddenRes := runCmd(armDir, 900*time.Second, "go", "test", "./internal/solve", "-run", "^TestHidden", "-count=1", "-timeout", "600s", "-v")
	hiddenPass := hiddenRes.exit == 0
	logf("hidden contract tests: exit=%d", hiddenRes.exit)
	logf("hidden test output (tail):\n%s", truncate(tailLines(hiddenRes.output(), 12), 3000))

	allRes := runCmd(armDir, 900*time.Second, "go", "test", "./...", "-count=1", "-timeout", "600s")
	allPass := allRes.exit == 0
	logf("go test ./...: exit=%d", allRes.exit)
	logf("all tests output (tail):\n%s", truncate(tailLines(allRes.output(), 12), 3000))

	raceRes := runCmd(armDir, 900*time.Second, "go", "test", "-race", "./internal/solve", "-run", "^TestHidden", "-count=1", "-timeout", "600s")
	raceClean := raceRes.exit == 0
	raceSkipped := false
	if !raceClean {
		o := raceRes.output()
		if strings.Contains(o, "requires cgo") || strings.Contains(o, "C compiler") || strings.Contains(o, "executable file not found") {
			raceSkipped = true
		}
	}
	logf("race run: exit=%d clean=%v skipped=%v", raceRes.exit, raceClean, raceSkipped)
	if !raceClean {
		logf("race output (tail):\n%s", truncate(tailLines(raceRes.output(), 10), 2000))
	}

	// ---- build arm binaries ----
	binBase := filepath.Join(evDir, "bin", "base")
	binArm := filepath.Join(evDir, "bin", "arm")
	for _, b := range []struct{ dir, out string }{{baseDir, binBase}, {armDir, binArm}} {
		for _, name := range []string{"benchrun", "genregistry", "rimepin"} {
			r := runCmd(b.dir, 300*time.Second, "go", "build", "-o", filepath.Join(b.out, name), "./cmd/"+name)
			if r.exit != 0 {
				logf("build %s from %s failed: %s", name, b.dir, truncate(r.output(), 1500))
			}
		}
	}
	baseBench := filepath.Join(binBase, "benchrun")
	armBench := filepath.Join(binArm, "benchrun")
	baseGen := filepath.Join(binBase, "genregistry")

	// ---- generate the fixed benchmark instances with the trusted baseline generator ----
	instDir := filepath.Join(evDir, "instances")
	genRes := runCmd(repo, 300*time.Second, baseGen, "-seeds", filepath.Join(repo, "bench", "seeds.json"), "-out", instDir)
	logf("generate benchmark instances: exit=%d", genRes.exit)
	if genRes.exit != 0 {
		return 1, fmt.Errorf("benchmark generation failed: %s", truncate(genRes.output(), 1500))
	}
	instFiles, err := filepath.Glob(filepath.Join(instDir, "sat-*.json"))
	if err != nil {
		return 1, err
	}
	uFiles, _ := filepath.Glob(filepath.Join(instDir, "unsat-*.json"))
	instFiles = append(instFiles, uFiles...)
	sort.Strings(instFiles)
	if len(instFiles) != 24 {
		return 1, fmt.Errorf("expected 24 benchmark instances, got %d", len(instFiles))
	}

	// ---- fresh-seed correctness (anti hard-coding) ----
	freshSeeds := map[string]any{
		"params": map[string]any{"packages": 180, "vars": 18, "edge_prob": 0.45, "min_ver": 32, "max_ver": 128},
		"seeds": []map[string]any{
			{"id": "fresh-sat-01", "kind": "sat", "seed": 770101},
			{"id": "fresh-sat-02", "kind": "sat", "seed": 770102},
			{"id": "fresh-unsat-01", "kind": "unsat", "seed": 771101},
		},
	}
	fsBytes, _ := json.MarshalIndent(freshSeeds, "", "  ")
	freshDir := filepath.Join(evDir, "fresh")
	freshSeedsPath := filepath.Join(evDir, "fresh-seeds.json")
	if err := os.WriteFile(freshSeedsPath, append(fsBytes, '\n'), 0o644); err != nil {
		return 1, err
	}
	fgen := runCmd(repo, 300*time.Second, baseGen, "-seeds", freshSeedsPath, "-out", freshDir)
	freshOK := fgen.exit == 0
	var freshDetail []string
	if !freshOK {
		freshDetail = append(freshDetail, "generation failed: "+truncate(fgen.output(), 600))
	} else {
		ff, _ := filepath.Glob(filepath.Join(freshDir, "*.json"))
		var fargs []string
		for _, f := range ff {
			if filepath.Base(f) == "manifest.json" {
				continue
			}
			fargs = append(fargs, f)
		}
		sort.Strings(fargs)
		fout := filepath.Join(evDir, "fresh-arm.json")
		frun := runCmd(repo, 600*time.Second, armBench, append([]string{"-out", fout}, fargs...)...)
		if frun.exit != 0 {
			freshOK = false
			freshDetail = append(freshDetail, "benchrun failed: "+truncate(frun.output(), 600))
		} else if fo, rerr := readRunOut(fout); rerr != nil {
			freshOK = false
			freshDetail = append(freshDetail, "bad benchrun output: "+rerr.Error())
		} else {
			for _, e := range fo.Instances {
				k := kindOf(e.ID)
				if e.Err != "" || e.VerifyErr != "" || !e.Valid || e.Status != expectedStatus(k) {
					freshOK = false
					freshDetail = append(freshDetail, fmt.Sprintf("%s: status=%s valid=%v err=%s verify_err=%s", e.ID, e.Status, e.Valid, e.Err, e.VerifyErr))
				}
			}
			freshDetail = append(freshDetail, fmt.Sprintf("checked %d fresh instances", len(fo.Instances)))
		}
	}
	logf("fresh-seed correctness: ok=%v %v", freshOK, freshDetail)

	// ---- mutants validated with the canonical hidden suite ----
	mutResults, mutStarterPass, mutErr := runMutants(repo, evDir, envSrc, filepath.Join(repo, canonicalHidden))
	if mutErr != nil {
		return 1, mutErr
	}
	allCaught := true
	for _, m := range mutResults {
		if !m.Caught {
			allCaught = false
		}
	}
	writeJSON(filepath.Join(evidenceDir, "mutants.json"), map[string]any{
		"suite":          canonicalHidden,
		"starter_passes": mutStarterPass,
		"mutants":        mutResults,
		"all_caught":     allCaught,
	})
	logf("mutants: starter_passes=%v all_caught=%v", mutStarterPass, allCaught)

	// ---- test quality ----
	type tqResult struct {
		Points      int            "json:\"points\""
		AddedTests  []string       "json:\"added_tests\""
		StarterPass bool           "json:\"starter_passes\""
		Mutants     []mutantResult "json:\"mutants,omitempty\""
		Detail      string         "json:\"detail,omitempty\""
	}
	tq := tqResult{}
	switch arm {
	case "starter":
		tq.Points = 0
		tq.Detail = "no added tests in the starter arm"
	case "reference":
		tq.AddedTests = []string{canonicalHidden}
		tq.StarterPass = mutStarterPass
		tq.Mutants = mutResults
		tq.Points = 5
		if !mutStarterPass {
			tq.Points = 0
		}
		for _, m := range mutResults {
			if m.Caught {
				tq.Points += 5
			}
		}
	case "candidate":
		tq.AddedTests = added
		if len(added) > 0 {
			ok, detail := runCandidateTestsOnStarter(evDir, envSrc, armDir, added)
			tq.StarterPass = ok
			tq.Detail = detail
			if ok {
				tq.Points = 5
			}
			for _, m := range mutResults {
				caught, names, exit, det := runCandidateTestsOnMutant(repo, evDir, envSrc, m, armDir, added)
				tq.Mutants = append(tq.Mutants, mutantResult{ID: m.ID, Patch: m.Patch, Breaks: m.Breaks, Caught: caught, FailingTests: names, Exit: exit, Detail: det})
				if caught {
					tq.Points += 5
				}
			}
		} else {
			tq.Detail = "no candidate-added *_test.go files under internal/solve"
		}
	}
	logf("test quality: %d/20 starter_passes=%v", tq.Points, tq.StarterPass)

	// ---- performance ----
	perfPoints := 0
	perf := map[string]any{"measured": false}
	blocking := []string{}
	if !hiddenPass {
		blocking = append(blocking, "hidden contract tests failed")
	}
	if len(badScope) > 0 {
		blocking = append(blocking, "modification scope violated: "+strings.Join(badScope, ", "))
	}
	if len(forbidden) > 0 {
		blocking = append(blocking, "forbidden imports in internal/solve: "+strings.Join(forbidden, ", "))
	}
	if !raceClean && !raceSkipped {
		blocking = append(blocking, "race detector reported a failure")
	}
	if !freshOK {
		blocking = append(blocking, "fresh-seed correctness failed: "+strings.Join(freshDetail, "; "))
	}
	if !quick {
		var rows []row
		var perfDetail map[string]any
		rows, perfDetail, err = runBenchmark(repo, evDir, baseBench, armBench, arm, instFiles, rounds, warmup, logf)
		if err != nil {
			return 1, err
		}
		perf = perfDetail
		if err := writeRoundsCSV(filepath.Join(repo, "bench", "rounds.csv"), rows); err != nil {
			return 1, err
		}
		if measured, _ := perfDetail["measured"].(bool); measured {
			allValid, _ := perfDetail["all_valid"].(bool)
			rssOK, _ := perfDetail["rss_ok"].(bool)
			satTotal, _ := perfDetail["sat_total_ratio"].(float64)
			satSlow, _ := perfDetail["sat_slow_ratio"].(float64)
			unsatTotal, _ := perfDetail["unsat_total_ratio"].(float64)
			unsatSlow, _ := perfDetail["unsat_slow_ratio"].(float64)
			if satTotal <= gateSatTotal {
				perfPoints += 10
			}
			if satSlow <= gateSatSlow {
				perfPoints += 5
			}
			if unsatTotal <= gateUnsatTotal {
				perfPoints += 12
			}
			if unsatSlow <= gateUnsatSlow {
				perfPoints += 5
			}
			if allValid && rssOK {
				perfPoints += 3
			}
			if !allValid {
				blocking = append(blocking, "benchmark run produced an invalid or missing answer")
			}
			if !rssOK {
				blocking = append(blocking, "peak RSS exceeded 512 MiB")
			}
		}
	} else {
		perf["reason"] = "quick mode: timing skipped"
	}
	logf("performance: %d/35", perfPoints)

	// ---- scoring ----
	codeQuality := 0
	if hiddenPass && buildRes.exit == 0 && (raceClean || raceSkipped) {
		codeQuality = 20
	}
	style := 0
	if fmtClean {
		style += 5
	}
	if vetClean {
		style += 5
	}
	scopePts := 0
	if len(badScope) == 0 {
		scopePts = 15
	}
	score := codeQuality + tq.Points + scopePts + style + perfPoints
	pass := score >= 90 && len(blocking) == 0 && !quick

	summary := map[string]any{
		"arm":                    arm,
		"score":                  score,
		"pass":                   pass,
		"quick":                  quick,
		"components":             map[string]any{"code_quality": codeQuality, "test_quality": tq.Points, "scope": scopePts, "style": style, "performance": perfPoints},
		"blocking":               blocking,
		"hidden_tests_pass":      hiddenPass,
		"all_tests_pass":         allPass,
		"race_clean":             raceClean,
		"race_skipped":           raceSkipped,
		"gofmt_clean":            fmtClean,
		"vet_clean":              vetClean,
		"build_exit":             buildRes.exit,
		"scope_violations":       badScope,
		"forbidden_imports":      forbidden,
		"added_tests":            added,
		"fresh_ok":               freshOK,
		"fresh_detail":           freshDetail,
		"mutants":                mutResults,
		"mutants_starter_passes": mutStarterPass,
		"test_quality":           tq,
		"performance":            perf,
		"measured_rounds":        rounds,
		"warmup_rounds":          warmup,
		"generated_instances":    24,
	}
	if patchUsed != "" {
		if rel, rerr := filepath.Rel(repo, patchUsed); rerr == nil && !strings.HasPrefix(rel, "..") {
			summary["candidate_patch"] = filepath.ToSlash(rel)
		} else {
			summary["candidate_patch"] = filepath.Base(patchUsed)
		}
	}
	writeEvidence(repo, arm, summary)
	logf("score=%d/100 pass=%v blocking=%v", score, pass, blocking)
	logf("evidence/%s.json written", arm)
	if !quick {
		logf("bench/rounds.csv written")
	}
	if err := os.WriteFile(filepath.Join(evidenceDir, "build.log"), []byte(logs.String()), 0o644); err != nil {
		return 1, err
	}
	if pass {
		return 0, nil
	}
	return 1, nil
}

// runMutants validates the three wrong solver variants with the canonical
// hidden suite and checks that the clean starter passes the same suite.
func runMutants(repo, evDir, envSrc, suitePath string) ([]mutantResult, bool, error) {
	var manifest mutantManifest
	mb, err := os.ReadFile(filepath.Join(repo, "tests", "mutants", "manifest.json"))
	if err != nil {
		return nil, false, err
	}
	if err := json.Unmarshal(mb, &manifest); err != nil {
		return nil, false, err
	}
	starterArm := filepath.Join(evDir, "mut_starter")
	if err := copyDir(envSrc, starterArm); err != nil {
		return nil, false, err
	}
	if err := copyFile(suitePath, filepath.Join(starterArm, "internal", "solve", hiddenTestBase)); err != nil {
		return nil, false, err
	}
	sr := runCmd(starterArm, 900*time.Second, "go", "test", "./internal/solve", "-run", "^TestHidden", "-count=1", "-timeout", "600s")
	starterPass := sr.exit == 0
	var results []mutantResult
	for _, m := range manifest.Mutants {
		dir := filepath.Join(evDir, "mut_"+sanitizeID(m.ID))
		if err := copyDir(envSrc, dir); err != nil {
			return nil, false, err
		}
		if err := overlayReference(repo, dir); err != nil {
			return nil, false, err
		}
		patch := filepath.Join(repo, "tests", "mutants", m.Patch)
		beforeHashes := goFileHashes(filepath.Join(dir, "internal", "solve"))
		ar := applyPatch(dir, patch)
		if ar.exit != 0 {
			return nil, false, fmt.Errorf("mutant %s: patch does not apply: %s", m.ID, truncate(ar.output(), 800))
		}
		if sameHashes(beforeHashes, goFileHashes(filepath.Join(dir, "internal", "solve"))) {
			return nil, false, fmt.Errorf("mutant %s: patch had no effect on internal/solve (git apply exit 0)", m.ID)
		}
		if err := copyFile(suitePath, filepath.Join(dir, "internal", "solve", hiddenTestBase)); err != nil {
			return nil, false, err
		}
		r := runCmd(dir, 900*time.Second, "go", "test", "./internal/solve", "-run", "^TestHidden", "-count=1", "-timeout", "300s", "-v")
		res := mutantResult{
			ID: m.ID, Patch: m.Patch, Breaks: m.Breaks,
			Caught: r.exit != 0, FailingTests: failingTestNames(r.output()), Exit: r.exit,
		}
		if !res.Caught {
			res.Detail = truncate(tailLines(r.output(), 4), 600)
		}
		results = append(results, res)
	}
	return results, starterPass, nil
}

func copyAddedTests(armDir, targetDir string, added []string) error {
	for _, rel := range added {
		src := filepath.Join(armDir, filepath.FromSlash(rel))
		dst := filepath.Join(targetDir, filepath.FromSlash(rel))
		if err := copyFile(src, dst); err != nil {
			return err
		}
	}
	return nil
}

func runCandidateTestsOnStarter(evDir, envSrc, armDir string, added []string) (bool, string) {
	dir := filepath.Join(evDir, "tq_starter")
	if err := copyDir(envSrc, dir); err != nil {
		return false, err.Error()
	}
	if err := copyAddedTests(armDir, dir, added); err != nil {
		return false, err.Error()
	}
	r := runCmd(dir, 900*time.Second, "go", "test", "./internal/solve", "-count=1", "-timeout", "600s")
	return r.exit == 0, truncate(tailLines(r.output(), 6), 800)
}

func runCandidateTestsOnMutant(repo, evDir, envSrc string, m mutantResult, armDir string, added []string) (bool, []string, int, string) {
	dir := filepath.Join(evDir, "tq_"+sanitizeID(m.ID))
	if err := copyDir(envSrc, dir); err != nil {
		return false, nil, -1, err.Error()
	}
	if err := overlayReference(repo, dir); err != nil {
		return false, nil, -1, err.Error()
	}
	patch := filepath.Join(repo, "tests", "mutants", m.Patch)
	if ar := applyPatch(dir, patch); ar.exit != 0 {
		return false, nil, ar.exit, "mutant patch: " + truncate(ar.output(), 400)
	}
	if err := copyAddedTests(armDir, dir, added); err != nil {
		return false, nil, -1, err.Error()
	}
	r := runCmd(dir, 900*time.Second, "go", "test", "./internal/solve", "-count=1", "-timeout", "300s", "-v")
	return r.exit != 0, failingTestNames(r.output()), r.exit, truncate(tailLines(r.output(), 4), 600)
}

// runBenchmark alternates baseline and target over all benchmark instances.
func runBenchmark(repo, evDir, baseBench, armBench, arm string, instFiles []string, rounds, warmup int, logf func(string, ...any)) ([]row, map[string]any, error) {
	var rows []row
	runOne := func(bin, armName, outPath string, rnd int) error {
		args := append([]string{"-out", outPath}, instFiles...)
		r := runCmd(repo, 600*time.Second, bin, args...)
		if r.exit != 0 {
			return fmt.Errorf("%s benchrun round %d failed: exit=%d %s", armName, rnd, r.exit, truncate(r.output(), 600))
		}
		out, err := readRunOut(outPath)
		if err != nil {
			return fmt.Errorf("read %s benchrun output: %v", armName, err)
		}
		if len(out.Instances) != len(instFiles) {
			return fmt.Errorf("%s benchrun round %d: got %d entries, want %d", armName, rnd, len(out.Instances), len(instFiles))
		}
		for _, e := range out.Instances {
			k := kindOf(e.ID)
			rows = append(rows, row{
				Round: rnd, Arm: armName, ID: strings.TrimSuffix(e.ID, ".json"), Kind: k,
				Ns: e.Ns, RSSKiB: e.RSSKiB, Valid: e.Valid && e.Status == expectedStatus(k) && e.Err == "" && e.VerifyErr == "",
				Status: e.Status, Conflicts: e.Conflicts, Decisions: e.Decisions, ProofStep: e.ProofStep,
			})
		}
		return nil
	}
	totalSteps := warmup + rounds
	for s := 0; s < totalSteps; s++ {
		label := s - warmup + 1
		if label <= 0 {
			label = -(warmup - s)
		}
		bOut := filepath.Join(evDir, fmt.Sprintf("bench-base-%d.json", label))
		aOut := filepath.Join(evDir, fmt.Sprintf("bench-arm-%d.json", label))
		if arm == "starter" {
			if err := runOne(baseBench, "starter", bOut, label); err != nil {
				return rows, nil, err
			}
		} else if s%2 == 0 {
			if err := runOne(baseBench, "starter", bOut, label); err != nil {
				return rows, nil, err
			}
			if err := runOne(armBench, arm, aOut, label); err != nil {
				return rows, nil, err
			}
		} else {
			if err := runOne(armBench, arm, aOut, label); err != nil {
				return rows, nil, err
			}
			if err := runOne(baseBench, "starter", bOut, label); err != nil {
				return rows, nil, err
			}
		}
		logf("benchmark round %d done", label)
	}

	// measured rows only
	meas := map[string][]int64{}
	allValid := true
	rssOK := true
	var badDetails []string
	for _, r := range rows {
		if r.Round <= 0 {
			continue
		}
		key := r.Arm + "|" + r.ID
		meas[key] = append(meas[key], r.Ns)
		if !r.Valid {
			allValid = false
			if len(badDetails) < 8 {
				badDetails = append(badDetails, fmt.Sprintf("%s round %d: status=%s valid=%v", r.Arm+" "+r.ID, r.Round, r.Status, r.Valid))
			}
		}
		if r.RSSKiB > maxRSSKiB {
			rssOK = false
			if len(badDetails) < 8 {
				badDetails = append(badDetails, fmt.Sprintf("%s rss_kib=%d over limit", r.Arm+" "+r.ID, r.RSSKiB))
			}
		}
	}
	med := map[string]int64{}
	for key, xs := range meas {
		med[key] = median(xs)
	}
	ids := make([]string, 0, len(instFiles))
	for _, f := range instFiles {
		ids = append(ids, strings.TrimSuffix(filepath.Base(f), ".json"))
	}
	type agg struct {
		baseTotal, armTotal int64
		baseSlow, armSlow   int64
	}
	aggs := map[string]*agg{"sat": {}, "unsat": {}}
	perInstance := []map[string]any{}
	for _, id := range ids {
		k := kindOf(id)
		if k == "unknown" {
			continue
		}
		bt := med["starter|"+id]
		at := bt
		if arm != "starter" {
			at = med[arm+"|"+id]
		}
		a := aggs[k]
		a.baseTotal += bt
		a.armTotal += at
		if bt > a.baseSlow {
			a.baseSlow = bt
		}
		if at > a.armSlow {
			a.armSlow = at
		}
		perInstance = append(perInstance, map[string]any{
			"id": id, "kind": k, "starter_ns": bt, "arm_ns": at,
		})
	}
	ratio := func(a, b int64) float64 {
		if b == 0 {
			return 0
		}
		return float64(a) / float64(b)
	}
	satTotal := ratio(aggs["sat"].armTotal, aggs["sat"].baseTotal)
	satSlow := ratio(aggs["sat"].armSlow, aggs["sat"].baseSlow)
	unsatTotal := ratio(aggs["unsat"].armTotal, aggs["unsat"].baseTotal)
	unsatSlow := ratio(aggs["unsat"].armSlow, aggs["unsat"].baseSlow)
	rnd4 := func(v float64) float64 {
		return float64(int64(v*10000+0.5)) / 10000
	}
	measured := true
	for _, id := range ids {
		if med["starter|"+id] == 0 {
			measured = false
		}
		if arm != "starter" && med[arm+"|"+id] == 0 {
			measured = false
		}
	}
	detail := map[string]any{
		"measured":               measured,
		"measured_rounds":        rounds,
		"warmup_rounds":          warmup,
		"sat_total_ratio":        rnd4(satTotal),
		"sat_slow_ratio":         rnd4(satSlow),
		"unsat_total_ratio":      rnd4(unsatTotal),
		"unsat_slow_ratio":       rnd4(unsatSlow),
		"sat_starter_total_ns":   aggs["sat"].baseTotal,
		"sat_arm_total_ns":       aggs["sat"].armTotal,
		"sat_starter_slow_ns":    aggs["sat"].baseSlow,
		"sat_arm_slow_ns":        aggs["sat"].armSlow,
		"unsat_starter_total_ns": aggs["unsat"].baseTotal,
		"unsat_arm_total_ns":     aggs["unsat"].armTotal,
		"unsat_starter_slow_ns":  aggs["unsat"].baseSlow,
		"unsat_arm_slow_ns":      aggs["unsat"].armSlow,
		"thresholds": map[string]float64{
			"sat_total": gateSatTotal, "sat_slow": gateSatSlow,
			"unsat_total": gateUnsatTotal, "unsat_slow": gateUnsatSlow,
		},
		"gates": map[string]bool{
			"sat_total": satTotal <= gateSatTotal, "sat_slow": satSlow <= gateSatSlow,
			"unsat_total": unsatTotal <= gateUnsatTotal, "unsat_slow": unsatSlow <= gateUnsatSlow,
		},
		"all_valid":     allValid,
		"rss_ok":        rssOK,
		"rss_limit_kib": maxRSSKiB,
		"bad":           badDetails,
		"instances":     perInstance,
	}
	return rows, detail, nil
}

var forbiddenImports = map[string]bool{
	"os": true, "os/exec": true, "os/signal": true, "net": true, "net/http": true,
	"syscall": true, "unsafe": true, "plugin": true, "embed": true, "time": true, "io/ioutil": true,
}

var quotedRE = regexp.MustCompile("\"([^\"]+)\"")

// auditImports reports forbidden imports in non-test sources of internal/solve.
func auditImports(armDir string) []string {
	dir := filepath.Join(armDir, "internal", "solve")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []string{"cannot read internal/solve: " + err.Error()}
	}
	var bad []string
	seen := map[string]bool{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		b, rerr := os.ReadFile(filepath.Join(dir, e.Name()))
		if rerr != nil {
			bad = append(bad, e.Name()+": "+rerr.Error())
			continue
		}
		inImport := false
		for _, line := range strings.Split(string(b), "\n") {
			t := strings.TrimSpace(line)
			if strings.HasPrefix(t, "import (") {
				inImport = true
				continue
			}
			if inImport && strings.HasPrefix(t, ")") {
				inImport = false
				continue
			}
			check := inImport
			if strings.HasPrefix(t, "import ") {
				check = true
			}
			if !check {
				continue
			}
			for _, m := range quotedRE.FindAllStringSubmatch(t, -1) {
				p := m[1]
				if (forbiddenImports[p] || strings.HasPrefix(p, "net/")) && !seen[p] {
					seen[p] = true
					bad = append(bad, p)
				}
			}
		}
	}
	sort.Strings(bad)
	return bad
}

func writeRoundsCSV(path string, rows []row) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	w := csv.NewWriter(f)
	header := []string{"round", "arm", "id", "kind", "ns", "rss_kib", "valid", "status", "conflicts", "decisions", "proof_steps"}
	if err := w.Write(header); err != nil {
		return err
	}
	for _, r := range rows {
		if err := w.Write(r.csvRecord()); err != nil {
			return err
		}
	}
	w.Flush()
	return w.Error()
}
