package updater

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

// SemVer is a parsed semantic version (major.minor.patch with optional pre-release).
type SemVer struct {
	Major      int
	Minor      int
	Patch      int
	PreRelease string
	Raw        string
}

// ParseSemVer parses a strict semantic version. A leading "v" is accepted.
func ParseSemVer(s string) (SemVer, error) {
	raw := strings.TrimSpace(s)
	if raw == "" {
		return SemVer{}, fmt.Errorf("empty version")
	}
	v := strings.TrimPrefix(raw, "v")
	v = strings.TrimPrefix(v, "V")
	core := v
	pre := ""
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		if v[i] == '+' {
			core = v[:i]
		} else {
			core = v[:i]
			rest := v[i+1:]
			if j := strings.IndexByte(rest, '+'); j >= 0 {
				pre = rest[:j]
			} else {
				pre = rest
			}
		}
	}
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return SemVer{}, fmt.Errorf("version %q must be major.minor.patch", raw)
	}
	nums := make([]int, 3)
	for i, p := range parts {
		if p == "" || (len(p) > 1 && p[0] == '0') {
			return SemVer{}, fmt.Errorf("version %q has invalid numeric component %q", raw, p)
		}
		for _, r := range p {
			if !unicode.IsDigit(r) {
				return SemVer{}, fmt.Errorf("version %q has invalid numeric component %q", raw, p)
			}
		}
		n, err := strconv.Atoi(p)
		if err != nil {
			return SemVer{}, fmt.Errorf("version %q: %w", raw, err)
		}
		nums[i] = n
	}
	if pre != "" {
		for _, ident := range strings.Split(pre, ".") {
			if ident == "" {
				return SemVer{}, fmt.Errorf("version %q has empty pre-release identifier", raw)
			}
		}
	}
	return SemVer{Major: nums[0], Minor: nums[1], Patch: nums[2], PreRelease: pre, Raw: raw}, nil
}

// CompareSemVer returns -1 if a<b, 0 if equal, +1 if a>b.
// Pre-release versions sort before the corresponding release (1.0.0-dev < 1.0.0).
func CompareSemVer(a, b string) (int, error) {
	va, err := ParseSemVer(a)
	if err != nil {
		return 0, err
	}
	vb, err := ParseSemVer(b)
	if err != nil {
		return 0, err
	}
	if va.Major != vb.Major {
		return cmpInt(va.Major, vb.Major), nil
	}
	if va.Minor != vb.Minor {
		return cmpInt(va.Minor, vb.Minor), nil
	}
	if va.Patch != vb.Patch {
		return cmpInt(va.Patch, vb.Patch), nil
	}
	return comparePre(va.PreRelease, vb.PreRelease), nil
}

// MustUpgrade reports whether candidate is strictly newer than current.
func MustUpgrade(current, candidate string) error {
	cmp, err := CompareSemVer(candidate, current)
	if err != nil {
		return err
	}
	if cmp <= 0 {
		return fmt.Errorf("%w: current %s candidate %s", ErrDowngrade, current, candidate)
	}
	return nil
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

func comparePre(a, b string) int {
	if a == b {
		return 0
	}
	if a == "" {
		return 1
	}
	if b == "" {
		return -1
	}
	as := strings.Split(a, ".")
	bs := strings.Split(b, ".")
	n := len(as)
	if len(bs) < n {
		n = len(bs)
	}
	for i := 0; i < n; i++ {
		if as[i] == bs[i] {
			continue
		}
		ai, aErr := strconv.Atoi(as[i])
		bi, bErr := strconv.Atoi(bs[i])
		aNum := aErr == nil && isNumericIdent(as[i])
		bNum := bErr == nil && isNumericIdent(bs[i])
		switch {
		case aNum && bNum:
			return cmpInt(ai, bi)
		case aNum:
			return -1
		case bNum:
			return 1
		default:
			if as[i] < bs[i] {
				return -1
			}
			return 1
		}
	}
	return cmpInt(len(as), len(bs))
}

func isNumericIdent(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}
