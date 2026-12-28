package solve

import (
	"fmt"
	"sort"
)

// Input limits fixed by the task statement.
const (
	MaxInputBytes          = 16 << 20
	MaxPackages            = 512
	MaxVersionsPerPackage  = 256
	MaxTotalVersions       = 32768
	MaxRootRequirements    = 256
	MaxDepsPerVersion      = 16
	MaxConflictsPerVersion = 16
	MaxNameLength          = 64
	MaxRangeLength         = 128
	MaxRangeTerms          = 8
	MaxVersionComponent    = 1000000
)

type inputDoc struct {
	Packages []inputPackage
	Root     []inputReq
}

type inputPackage struct {
	Name     string
	Versions []inputVersion
}

type inputVersion struct {
	Version   string
	Deps      []inputReq
	Conflicts []inputReq
}

type inputReq struct {
	Name  string
	Range string
}

type version [3]int

func (v version) String() string {
	return fmt.Sprintf("%d.%d.%d", v[0], v[1], v[2])
}

func (v version) less(o version) bool {
	if v[0] != o[0] {
		return v[0] < o[0]
	}
	if v[1] != o[1] {
		return v[1] < o[1]
	}
	return v[2] < o[2]
}

// rangeSpec is the conjunction of comparator terms. Because every term is a
// bound on a totally ordered version space, the matching versions of one
// package always form a contiguous interval of its sorted version list.
type rangeSpec struct {
	any       bool
	hasLo     bool
	lo        version
	loInclude bool
	hasHi     bool
	hi        version
	hiInclude bool
}

func (r *rangeSpec) addLower(v version, inclusive bool) {
	if !r.hasLo || r.lo.less(v) {
		r.hasLo, r.lo, r.loInclude = true, v, inclusive
	} else if r.lo == v && !inclusive {
		r.loInclude = false
	}
}

func (r *rangeSpec) addUpper(v version, inclusive bool) {
	if !r.hasHi || v.less(r.hi) {
		r.hasHi, r.hi, r.hiInclude = true, v, inclusive
	} else if r.hi == v && !inclusive {
		r.hiInclude = false
	}
}

func (r *rangeSpec) match(v version) bool {
	if r.any {
		return true
	}
	if r.hasLo {
		if v.less(r.lo) {
			return false
		}
		if v == r.lo && !r.loInclude {
			return false
		}
	}
	if r.hasHi {
		if r.hi.less(v) {
			return false
		}
		if v == r.hi && !r.hiInclude {
			return false
		}
	}
	return true
}

func parseVersion(s string) (version, error) {
	var out version
	i := 0
	for part := 0; part < 3; part++ {
		start := i
		n := 0
		for i < len(s) && s[i] != '.' {
			c := s[i]
			if c < '0' || c > '9' {
				return out, fmt.Errorf("%w: bad version %q", ErrInvalidInput, s)
			}
			n = n*10 + int(c-'0')
			if n > MaxVersionComponent {
				return out, fmt.Errorf("%w: version component too large in %q", ErrInvalidInput, s)
			}
			i++
		}
		if i == start || i-start > 7 || (i-start > 1 && s[start] == '0') {
			return out, fmt.Errorf("%w: bad version %q", ErrInvalidInput, s)
		}
		out[part] = n
		if part < 2 {
			if i >= len(s) || s[i] != '.' {
				return out, fmt.Errorf("%w: bad version %q", ErrInvalidInput, s)
			}
			i++
		}
	}
	if i != len(s) {
		return out, fmt.Errorf("%w: bad version %q", ErrInvalidInput, s)
	}
	return out, nil
}

func validName(s string) bool {
	if len(s) == 0 || len(s) > MaxNameLength {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-'
		if !ok {
			return false
		}
		if i == 0 && (c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func parseRange(s string) (rangeSpec, error) {
	var r rangeSpec
	if len(s) == 0 || len(s) > MaxRangeLength {
		return r, fmt.Errorf("%w: bad range %q", ErrInvalidInput, s)
	}
	if s == "*" {
		r.any = true
		return r, nil
	}
	i := 0
	terms := 0
	for i < len(s) {
		for i < len(s) && (s[i] == ' ' || s[i] == ',' || s[i] == '\t') {
			i++
		}
		if i >= len(s) {
			break
		}
		start := i
		for i < len(s) && s[i] != ' ' && s[i] != ',' && s[i] != '\t' {
			i++
		}
		f := s[start:i]
		terms++
		if terms > MaxRangeTerms {
			return r, fmt.Errorf("%w: bad range %q", ErrInvalidInput, s)
		}
		var op string
		switch {
		case len(f) >= 2 && f[0] == '>' && f[1] == '=':
			op = ">="
		case len(f) >= 2 && f[0] == '<' && f[1] == '=':
			op = "<="
		case len(f) >= 1 && f[0] == '>':
			op = ">"
		case len(f) >= 1 && f[0] == '<':
			op = "<"
		case len(f) >= 1 && f[0] == '=':
			op = "="
		default:
			return r, fmt.Errorf("%w: bad range %q", ErrInvalidInput, s)
		}
		v, err := parseVersion(f[len(op):])
		if err != nil {
			return r, err
		}
		switch op {
		case ">=":
			r.addLower(v, true)
		case ">":
			r.addLower(v, false)
		case "<=":
			r.addUpper(v, true)
		case "<":
			r.addUpper(v, false)
		case "=":
			r.addLower(v, true)
			r.addUpper(v, true)
		}
	}
	if terms == 0 {
		return r, fmt.Errorf("%w: bad range %q", ErrInvalidInput, s)
	}
	return r, nil
}

// jparser is a small strict JSON reader for the registry schema.
type jparser struct {
	b []byte
	i int
}

func (p *jparser) ws() {
	for p.i < len(p.b) {
		switch p.b[p.i] {
		case ' ', '\t', '\r', '\n':
			p.i++
		default:
			return
		}
	}
}

func (p *jparser) syntax(msg string) error {
	return fmt.Errorf("%w: %s at byte %d", ErrInvalidJSON, msg, p.i)
}

func (p *jparser) schema(msg string) error {
	return fmt.Errorf("%w: %s at byte %d", ErrInvalidInput, msg, p.i)
}

func (p *jparser) expect(c byte) error {
	p.ws()
	if p.i >= len(p.b) || p.b[p.i] != c {
		return p.syntax("expected " + string(c))
	}
	p.i++
	return nil
}

func hexVal(c byte) (rune, bool) {
	switch {
	case c >= '0' && c <= '9':
		return rune(c - '0'), true
	case c >= 'a' && c <= 'f':
		return rune(c-'a') + 10, true
	case c >= 'A' && c <= 'F':
		return rune(c-'A') + 10, true
	}
	return 0, false
}

// parseString reads one JSON string. Strings without escapes are sliced
// directly out of the input buffer.
func (p *jparser) parseString() (string, error) {
	p.ws()
	if p.i >= len(p.b) || p.b[p.i] != '"' {
		return "", p.syntax("expected string")
	}
	p.i++
	start := p.i
	for p.i < len(p.b) {
		c := p.b[p.i]
		if c == '"' {
			s := string(p.b[start:p.i])
			p.i++
			return s, nil
		}
		if c == '\\' {
			return p.parseStringEscaped(start)
		}
		if c < 0x20 {
			return "", p.syntax("control character in string")
		}
		p.i++
	}
	return "", p.syntax("unterminated string")
}

func (p *jparser) parseStringEscaped(start int) (string, error) {
	out := append([]byte(nil), p.b[start:p.i]...)
	for p.i < len(p.b) {
		c := p.b[p.i]
		p.i++
		switch {
		case c == '"':
			return string(out), nil
		case c == '\\':
			if p.i >= len(p.b) {
				return "", p.syntax("unfinished escape")
			}
			e := p.b[p.i]
			p.i++
			switch e {
			case '"', '\\', '/':
				out = append(out, e)
			case 'b':
				out = append(out, '\b')
			case 'f':
				out = append(out, '\f')
			case 'n':
				out = append(out, '\n')
			case 'r':
				out = append(out, '\r')
			case 't':
				out = append(out, '\t')
			case 'u':
				var r rune
				for k := 0; k < 4; k++ {
					if p.i >= len(p.b) {
						return "", p.syntax("unfinished unicode escape")
					}
					h, ok := hexVal(p.b[p.i])
					if !ok {
						return "", p.syntax("bad unicode escape")
					}
					r = r*16 + h
					p.i++
				}
				out = append(out, []byte(string(r))...)
			default:
				return "", p.syntax("bad escape")
			}
		case c < 0x20:
			return "", p.syntax("control character in string")
		default:
			out = append(out, c)
		}
	}
	return "", p.syntax("unterminated string")
}

const (
	keyUnknown = iota
	keyName
	keyRange
	keyVersion
	keyDeps
	keyConflicts
	keyPackages
	keyRoot
	keyVersions
)

func keyBytesEqual(b []byte, s string) bool {
	if len(b) != len(s) {
		return false
	}
	for i := 0; i < len(b); i++ {
		if b[i] != s[i] {
			return false
		}
	}
	return true
}

func keyCodeBytes(b []byte) int {
	switch len(b) {
	case 4:
		if keyBytesEqual(b, "name") {
			return keyName
		}
		if keyBytesEqual(b, "deps") {
			return keyDeps
		}
		if keyBytesEqual(b, "root") {
			return keyRoot
		}
	case 5:
		if keyBytesEqual(b, "range") {
			return keyRange
		}
	case 7:
		if keyBytesEqual(b, "version") {
			return keyVersion
		}
	case 8:
		if keyBytesEqual(b, "packages") {
			return keyPackages
		}
		if keyBytesEqual(b, "versions") {
			return keyVersions
		}
	case 9:
		if keyBytesEqual(b, "conflicts") {
			return keyConflicts
		}
	}
	return keyUnknown
}

func keyCodeString(s string) int {
	switch s {
	case "name":
		return keyName
	case "range":
		return keyRange
	case "version":
		return keyVersion
	case "deps":
		return keyDeps
	case "conflicts":
		return keyConflicts
	case "packages":
		return keyPackages
	case "root":
		return keyRoot
	case "versions":
		return keyVersions
	}
	return keyUnknown
}

// parseKey reads an object key without allocating a string in the common case
// of an escape-free key. Keys containing escapes fall back to parseString so
// their decoded value is classified exactly as before.
func (p *jparser) parseKey() (int, error) {
	p.ws()
	if p.i >= len(p.b) || p.b[p.i] != '"' {
		return keyUnknown, p.syntax("expected string")
	}
	start := p.i + 1
	j := start
	for j < len(p.b) {
		c := p.b[j]
		if c == '"' {
			p.i = j + 1
			return keyCodeBytes(p.b[start:j]), nil
		}
		if c == '\\' {
			p.i = start - 1
			s, err := p.parseString()
			if err != nil {
				return keyUnknown, err
			}
			return keyCodeString(s), nil
		}
		if c < 0x20 {
			p.i = j
			return keyUnknown, p.syntax("control character in string")
		}
		j++
	}
	p.i = j
	return keyUnknown, p.syntax("unterminated string")
}

func (p *jparser) parseStringField(what string) (string, error) {
	p.ws()
	if p.i >= len(p.b) || p.b[p.i] != '"' {
		return "", p.schema(what + " must be a string")
	}
	return p.parseString()
}

func (p *jparser) parseReqArray(what string, dst *[]inputReq) error {
	p.ws()
	if p.i >= len(p.b) || p.b[p.i] != '[' {
		return p.schema(what + " must be an array")
	}
	p.i++
	p.ws()
	if p.i < len(p.b) && p.b[p.i] == ']' {
		p.i++
		return nil
	}
	if *dst == nil {
		*dst = make([]inputReq, 0, 4)
	}
	for {
		p.ws()
		if p.i >= len(p.b) || p.b[p.i] != '{' {
			return p.schema("requirement must be an object")
		}
		p.i++
		var req inputReq
		haveName, haveRange := false, false
		p.ws()
		if p.i < len(p.b) && p.b[p.i] == '}' {
			return p.schema("requirement needs name and range")
		}
		for {
			key, err := p.parseKey()
			if err != nil {
				return err
			}
			if err := p.expect(':'); err != nil {
				return err
			}
			switch key {
			case keyName:
				v, err := p.parseStringField("name")
				if err != nil {
					return err
				}
				req.Name = v
				haveName = true
			case keyRange:
				v, err := p.parseStringField("range")
				if err != nil {
					return err
				}
				req.Range = v
				haveRange = true
			default:
				return p.schema("unknown requirement field")
			}
			p.ws()
			if p.i >= len(p.b) {
				return p.syntax("unterminated object")
			}
			if p.b[p.i] == ',' {
				p.i++
				continue
			}
			if p.b[p.i] == '}' {
				p.i++
				break
			}
			return p.syntax("expected , or }")
		}
		if !haveName || !haveRange {
			return p.schema("requirement needs name and range")
		}
		*dst = append(*dst, req)
		p.ws()
		if p.i >= len(p.b) {
			return p.syntax("unterminated array")
		}
		if p.b[p.i] == ',' {
			p.i++
			continue
		}
		if p.b[p.i] == ']' {
			p.i++
			return nil
		}
		return p.syntax("expected , or ]")
	}
}

func (p *jparser) parseVersionObj(v *inputVersion) error {
	p.ws()
	if p.i >= len(p.b) || p.b[p.i] != '{' {
		return p.schema("version must be an object")
	}
	p.i++
	haveVersion := false
	p.ws()
	if p.i < len(p.b) && p.b[p.i] == '}' {
		p.i++
	} else {
		for {
			key, err := p.parseKey()
			if err != nil {
				return err
			}
			if err := p.expect(':'); err != nil {
				return err
			}
			switch key {
			case keyVersion:
				sv, err := p.parseStringField("version")
				if err != nil {
					return err
				}
				v.Version = sv
				haveVersion = true
			case keyDeps:
				if err := p.parseReqArray("deps", &v.Deps); err != nil {
					return err
				}
			case keyConflicts:
				if err := p.parseReqArray("conflicts", &v.Conflicts); err != nil {
					return err
				}
			default:
				return p.schema("unknown version field")
			}
			p.ws()
			if p.i >= len(p.b) {
				return p.syntax("unterminated object")
			}
			if p.b[p.i] == ',' {
				p.i++
				continue
			}
			if p.b[p.i] == '}' {
				p.i++
				break
			}
			return p.syntax("expected , or }")
		}
	}
	if !haveVersion {
		return p.schema("version entry needs version")
	}
	return nil
}

func (p *jparser) parsePackageObj(pkg *inputPackage) error {
	p.ws()
	if p.i >= len(p.b) || p.b[p.i] != '{' {
		return p.schema("package must be an object")
	}
	p.i++
	haveName, haveVersions := false, false
	p.ws()
	if p.i < len(p.b) && p.b[p.i] == '}' {
		p.i++
	} else {
		for {
			key, err := p.parseKey()
			if err != nil {
				return err
			}
			if err := p.expect(':'); err != nil {
				return err
			}
			switch key {
			case keyName:
				sv, err := p.parseStringField("name")
				if err != nil {
					return err
				}
				pkg.Name = sv
				haveName = true
			case keyVersions:
				p.ws()
				if p.i >= len(p.b) || p.b[p.i] != '[' {
					return p.schema("versions must be an array")
				}
				p.i++
				p.ws()
				if p.i < len(p.b) && p.b[p.i] == ']' {
					p.i++
				} else {
					for {
						var v inputVersion
						if err := p.parseVersionObj(&v); err != nil {
							return err
						}
						pkg.Versions = append(pkg.Versions, v)
						p.ws()
						if p.i >= len(p.b) {
							return p.syntax("unterminated array")
						}
						if p.b[p.i] == ',' {
							p.i++
							continue
						}
						if p.b[p.i] == ']' {
							p.i++
							break
						}
						return p.syntax("expected , or ]")
					}
				}
				haveVersions = true
			default:
				return p.schema("unknown package field")
			}
			p.ws()
			if p.i >= len(p.b) {
				return p.syntax("unterminated object")
			}
			if p.b[p.i] == ',' {
				p.i++
				continue
			}
			if p.b[p.i] == '}' {
				p.i++
				break
			}
			return p.syntax("expected , or }")
		}
	}
	if !haveName || !haveVersions {
		return p.schema("package needs name and versions")
	}
	return nil
}

func decodeInput(raw []byte) (*inputDoc, error) {
	if len(raw) > MaxInputBytes {
		return nil, fmt.Errorf("%w: input is %d bytes, limit is %d", ErrLimitExceeded, len(raw), MaxInputBytes)
	}
	p := &jparser{b: raw}
	p.ws()
	if p.i >= len(p.b) || p.b[p.i] != '{' {
		return nil, p.syntax("expected top-level object")
	}
	p.i++
	doc := &inputDoc{}
	havePackages := false
	p.ws()
	if p.i < len(p.b) && p.b[p.i] == '}' {
		p.i++
	} else {
		for {
			key, err := p.parseKey()
			if err != nil {
				return nil, err
			}
			if err := p.expect(':'); err != nil {
				return nil, err
			}
			switch key {
			case keyPackages:
				if havePackages {
					return nil, p.schema("duplicate packages field")
				}
				p.ws()
				if p.i >= len(p.b) || p.b[p.i] != '[' {
					return nil, p.schema("packages must be an array")
				}
				p.i++
				p.ws()
				if p.i < len(p.b) && p.b[p.i] == ']' {
					p.i++
					doc.Packages = []inputPackage{}
				} else {
					for {
						var pkg inputPackage
						if err := p.parsePackageObj(&pkg); err != nil {
							return nil, err
						}
						doc.Packages = append(doc.Packages, pkg)
						p.ws()
						if p.i >= len(p.b) {
							return nil, p.syntax("unterminated array")
						}
						if p.b[p.i] == ',' {
							p.i++
							continue
						}
						if p.b[p.i] == ']' {
							p.i++
							break
						}
						return nil, p.syntax("expected , or ]")
					}
				}
				havePackages = true
			case keyRoot:
				if err := p.parseReqArray("root", &doc.Root); err != nil {
					return nil, err
				}
			default:
				return nil, p.schema("unknown top-level field")
			}
			p.ws()
			if p.i >= len(p.b) {
				return nil, p.syntax("unterminated object")
			}
			if p.b[p.i] == ',' {
				p.i++
				continue
			}
			if p.b[p.i] == '}' {
				p.i++
				break
			}
			return nil, p.syntax("expected , or }")
		}
	}
	p.ws()
	if p.i != len(p.b) {
		return nil, p.syntax("trailing content after document")
	}
	if !havePackages {
		return nil, fmt.Errorf("%w: packages is required", ErrInvalidInput)
	}
	return doc, nil
}

type lit32 = int32

func mkLit(v int, neg bool) lit32 {
	if neg {
		return int32(v)<<1 | 1
	}
	return int32(v) << 1
}

func varOf(l lit32) int     { return int(l >> 1) }
func negLit(l lit32) lit32  { return l ^ 1 }
func litIsNeg(l lit32) bool { return l&1 == 1 }

// depSpec, conflictSpec and rootSpec store the matching versions as the
// half-open interval [lo, hi) of the target package's ascending version list.
// A range always selects a contiguous interval, so no per-requirement match
// slice needs to be materialised.
type depSpec struct {
	target int
	lo, hi int
}

type conflictSpec struct {
	target int
	lo, hi int
}

type rootSpec struct {
	pkg    int
	lo, hi int
}

type versionInfo struct {
	text      string
	num       version
	deps      []depSpec
	conflicts []conflictSpec
}

type pkgInfo struct {
	name     string
	versions []versionInfo
	asc      []int // version indexes sorted ascending by version
	ascPos   []int // inverse of asc: ascPos[version index] = position in asc
}

type instance struct {
	pkgs     []pkgInfo
	root     []rootSpec
	clauses  [][]lit32
	arena    []lit32
	varName  []string
	varPkg   []int
	varVer   []int
	pkgRoot  []int
	firstVar []int
}

func (inst *instance) numVars() int { return len(inst.varName) }

func (inst *instance) varOf(pkg, ver int) int {
	return inst.firstVar[pkg] + ver
}

// matchRange returns the half-open interval [lo, hi) of ascending version
// positions matched by spec.
func (inst *instance) matchRange(spec *rangeSpec, pkg int) (int, int) {
	p := &inst.pkgs[pkg]
	if spec.any {
		return 0, len(p.asc)
	}
	lo, hi := 0, len(p.asc)
	if spec.hasLo {
		a, b := 0, len(p.asc)
		for a < b {
			m := int(uint(a+b) >> 1)
			v := p.versions[p.asc[m]].num
			below := v.less(spec.lo) || (v == spec.lo && !spec.loInclude)
			if below {
				a = m + 1
			} else {
				b = m
			}
		}
		lo = a
	}
	if spec.hasHi {
		a, b := 0, len(p.asc)
		for a < b {
			m := int(uint(a+b) >> 1)
			v := p.versions[p.asc[m]].num
			above := spec.hi.less(v) || (v == spec.hi && !spec.hiInclude)
			if above {
				b = m
			} else {
				a = m + 1
			}
		}
		hi = a
	}
	if lo >= hi {
		return 0, 0
	}
	return lo, hi
}

// parseInstance validates and compiles one registry document.
func parseInstance(raw []byte) (*instance, error) {
	doc, err := decodeInput(raw)
	if err != nil {
		return nil, err
	}
	if doc.Packages == nil {
		return nil, fmt.Errorf("%w: packages is required", ErrInvalidInput)
	}
	if len(doc.Packages) > MaxPackages {
		return nil, fmt.Errorf("%w: %d packages, limit is %d", ErrLimitExceeded, len(doc.Packages), MaxPackages)
	}
	if len(doc.Root) > MaxRootRequirements {
		return nil, fmt.Errorf("%w: %d root requirements, limit is %d", ErrLimitExceeded, len(doc.Root), MaxRootRequirements)
	}
	inst := &instance{}
	pkgIndex := make(map[string]int, len(doc.Packages))
	totalVersions := 0
	for _, ip := range doc.Packages {
		if !validName(ip.Name) {
			return nil, fmt.Errorf("%w: bad package name %q", ErrInvalidInput, ip.Name)
		}
		if _, dup := pkgIndex[ip.Name]; dup {
			return nil, fmt.Errorf("%w: duplicate package %q", ErrInvalidInput, ip.Name)
		}
		if len(ip.Versions) == 0 {
			return nil, fmt.Errorf("%w: package %q has no versions", ErrInvalidInput, ip.Name)
		}
		if len(ip.Versions) > MaxVersionsPerPackage {
			return nil, fmt.Errorf("%w: package %q has %d versions, limit is %d", ErrLimitExceeded, ip.Name, len(ip.Versions), MaxVersionsPerPackage)
		}
		pkgIndex[ip.Name] = len(inst.pkgs)
		p := pkgInfo{name: ip.Name, versions: make([]versionInfo, len(ip.Versions)), asc: make([]int, len(ip.Versions)), ascPos: make([]int, len(ip.Versions))}
		seenVer := make(map[string]bool, len(ip.Versions))
		for vi, iv := range ip.Versions {
			if seenVer[iv.Version] {
				return nil, fmt.Errorf("%w: duplicate version %q in package %q", ErrInvalidInput, iv.Version, ip.Name)
			}
			seenVer[iv.Version] = true
			num, err := parseVersion(iv.Version)
			if err != nil {
				return nil, err
			}
			if len(iv.Deps) > MaxDepsPerVersion {
				return nil, fmt.Errorf("%w: version %s@%s has %d deps, limit is %d", ErrLimitExceeded, ip.Name, iv.Version, len(iv.Deps), MaxDepsPerVersion)
			}
			if len(iv.Conflicts) > MaxConflictsPerVersion {
				return nil, fmt.Errorf("%w: version %s@%s has %d conflicts, limit is %d", ErrLimitExceeded, ip.Name, iv.Version, len(iv.Conflicts), MaxConflictsPerVersion)
			}
			p.versions[vi] = versionInfo{text: iv.Version, num: num}
			p.asc[vi] = vi
		}
		sort.SliceStable(p.asc, func(i, j int) bool {
			return p.versions[p.asc[i]].num.less(p.versions[p.asc[j]].num)
		})
		for pos, vi := range p.asc {
			p.ascPos[vi] = pos
		}
		totalVersions += len(ip.Versions)
		inst.pkgs = append(inst.pkgs, p)
	}
	if totalVersions > MaxTotalVersions {
		return nil, fmt.Errorf("%w: %d total versions, limit is %d", ErrLimitExceeded, totalVersions, MaxTotalVersions)
	}

	inst.firstVar = make([]int, len(inst.pkgs))
	inst.pkgRoot = make([]int, len(inst.pkgs))
	for i := range inst.pkgRoot {
		inst.pkgRoot[i] = -1
	}
	totalVars := 0
	for pi, ip := range doc.Packages {
		inst.firstVar[pi] = totalVars
		totalVars += len(ip.Versions)
	}
	inst.varName = make([]string, totalVars)
	inst.varPkg = make([]int, totalVars)
	inst.varVer = make([]int, totalVars)
	for pi, ip := range doc.Packages {
		for vi, iv := range ip.Versions {
			v := inst.firstVar[pi] + vi
			inst.varName[v] = ip.Name + "@" + iv.Version
			inst.varPkg[v] = pi
			inst.varVer[v] = vi
		}
	}

	for _, r := range doc.Root {
		pi, ok := pkgIndex[r.Name]
		if !ok {
			return nil, fmt.Errorf("%w: root requires %q", ErrUnknownPackage, r.Name)
		}
		spec, err := parseRange(r.Range)
		if err != nil {
			return nil, err
		}
		if inst.pkgRoot[pi] < 0 {
			inst.pkgRoot[pi] = len(inst.root)
		}
		lo, hi := inst.matchRange(&spec, pi)
		inst.root = append(inst.root, rootSpec{pkg: pi, lo: lo, hi: hi})
	}

	for pi, ip := range doc.Packages {
		for vi, iv := range ip.Versions {
			if len(iv.Deps) > 0 {
				ds := make([]depSpec, 0, len(iv.Deps))
				for _, d := range iv.Deps {
					ti, ok := pkgIndex[d.Name]
					if !ok {
						return nil, fmt.Errorf("%w: dependency of %s@%s requires %q", ErrUnknownPackage, ip.Name, iv.Version, d.Name)
					}
					spec, err := parseRange(d.Range)
					if err != nil {
						return nil, err
					}
					lo, hi := inst.matchRange(&spec, ti)
					ds = append(ds, depSpec{target: ti, lo: lo, hi: hi})
				}
				inst.pkgs[pi].versions[vi].deps = ds
			}
			if len(iv.Conflicts) > 0 {
				cs := make([]conflictSpec, 0, len(iv.Conflicts))
				for _, c := range iv.Conflicts {
					ti, ok := pkgIndex[c.Name]
					if !ok {
						return nil, fmt.Errorf("%w: conflict of %s@%s names %q", ErrUnknownPackage, ip.Name, iv.Version, c.Name)
					}
					spec, err := parseRange(c.Range)
					if err != nil {
						return nil, err
					}
					lo, hi := inst.matchRange(&spec, ti)
					cs = append(cs, conflictSpec{target: ti, lo: lo, hi: hi})
				}
				inst.pkgs[pi].versions[vi].conflicts = cs
			}
		}
	}
	inst.buildClauses()
	return inst, nil
}

// buildClauses creates the canonical input clause set in one flat arena. The
// order is fixed: at-most-one clauses per package, root clauses, dependency
// clauses, conflict clauses. Tautologies are omitted and duplicate literals are
// collapsed, so every clause is a set.
func (inst *instance) buildClauses() {
	// Precompute the exact number of clauses and literals so the arena is
	// allocated once with the right capacity.
	clauseCount, litCount := 0, 0
	for pi := range inst.pkgs {
		n := len(inst.pkgs[pi].versions)
		pairs := n * (n - 1) / 2
		clauseCount += pairs
		litCount += pairs * 2
	}
	for _, r := range inst.root {
		m := r.hi - r.lo
		total := len(inst.pkgs[r.pkg].versions)
		clauseCount++ // the positive root clause (possibly empty)
		litCount += m
		non := total - m
		clauseCount += non
		litCount += non
	}
	for pi := range inst.pkgs {
		p := &inst.pkgs[pi]
		for vi := range p.versions {
			for _, d := range p.versions[vi].deps {
				if d.target == pi {
					pos := p.ascPos[vi]
					if pos >= d.lo && pos < d.hi {
						continue
					}
				}
				clauseCount++
				litCount += 1 + (d.hi - d.lo)
			}
			for _, c := range p.versions[vi].conflicts {
				clauseCount += c.hi - c.lo
				litCount += c.hi - c.lo
				for pos := c.lo; pos < c.hi; pos++ {
					if !(c.target == pi && p.asc[pos] == vi) {
						litCount++
					}
				}
			}
		}
	}
	flat := make([]lit32, 0, litCount)
	offsets := make([]int32, 0, clauseCount)

	// At most one version per package: pairwise clauses.
	for pi := range inst.pkgs {
		n := len(inst.pkgs[pi].versions)
		base := inst.firstVar[pi]
		for i := 0; i < n; i++ {
			ni := mkLit(base+i, true)
			for j := i + 1; j < n; j++ {
				flat = append(flat, ni, mkLit(base+j, true))
				offsets = append(offsets, int32(len(flat)))
			}
		}
	}
	// Root requirements.
	for _, r := range inst.root {
		p := &inst.pkgs[r.pkg]
		total := len(p.versions)
		for vi := 0; vi < total; vi++ {
			if pos := p.ascPos[vi]; pos >= r.lo && pos < r.hi {
				flat = append(flat, mkLit(inst.varOf(r.pkg, vi), false))
			}
		}
		offsets = append(offsets, int32(len(flat)))
		for vi := 0; vi < total; vi++ {
			if pos := p.ascPos[vi]; pos >= r.lo && pos < r.hi {
				continue
			}
			flat = append(flat, mkLit(inst.varOf(r.pkg, vi), true))
			offsets = append(offsets, int32(len(flat)))
		}
	}
	// Dependencies and conflicts.
	for pi := range inst.pkgs {
		p := &inst.pkgs[pi]
		for vi := range p.versions {
			v := inst.varOf(pi, vi)
			for _, d := range p.versions[vi].deps {
				if d.target == pi {
					pos := p.ascPos[vi]
					if pos >= d.lo && pos < d.hi {
						continue
					}
				}
				flat = append(flat, mkLit(v, true))
				dp := &inst.pkgs[d.target]
				for pos := d.hi - 1; pos >= d.lo; pos-- {
					flat = append(flat, mkLit(inst.varOf(d.target, dp.asc[pos]), false))
				}
				offsets = append(offsets, int32(len(flat)))
			}
			for _, c := range p.versions[vi].conflicts {
				cp := &inst.pkgs[c.target]
				for pos := c.hi - 1; pos >= c.lo; pos-- {
					wi := cp.asc[pos]
					if c.target == pi && wi == vi {
						flat = append(flat, mkLit(v, true))
					} else {
						flat = append(flat, mkLit(v, true), mkLit(inst.varOf(c.target, wi), true))
					}
					offsets = append(offsets, int32(len(flat)))
				}
			}
		}
	}
	inst.clauses = make([][]lit32, len(offsets))
	prev := int32(0)
	for i, end := range offsets {
		inst.clauses[i] = flat[prev:end:end]
		prev = end
	}
}

func (inst *instance) litName(l lit32) string {
	if litIsNeg(l) {
		return "!" + inst.varName[varOf(l)]
	}
	return inst.varName[varOf(l)]
}

// clauseNames converts a clause to the canonical sorted literal list used in proofs.
func (inst *instance) clauseNames(c []lit32) []string {
	if len(c) == 0 {
		return []string{}
	}
	out := make([]string, len(c))
	for i, l := range c {
		out[i] = inst.litName(l)
	}
	sort.Strings(out)
	return out
}

// resolveOn resolves clauses a and b on variable v. a and b contain opposite
// polarities of v. The resolvent is returned as a deduplicated set.
func resolveOn(a, b []lit32, v int) []lit32 {
	out := make([]lit32, 0, len(a)+len(b))
	add := func(l lit32) {
		for _, x := range out {
			if x == l {
				return
			}
		}
		out = append(out, l)
	}
	for _, l := range a {
		if varOf(l) != v {
			add(l)
		}
	}
	for _, l := range b {
		if varOf(l) != v {
			add(l)
		}
	}
	return out
}
