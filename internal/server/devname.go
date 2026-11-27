package server

import (
	"crypto/rand"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// Device name templates. A template is the name of a new device and may use
// two variables:
//
//	$RAND8    8 random capital characters (0-9, A-F), e.g. 3F9A01BC
//	$AUTONUM  the lowest free number from 1: 1, 2, 3, ...
//
// A name that is already taken gets "-1", "-2", ... appended. Final names
// follow deviceNameRE: 1 to 40 ASCII letters, digits, dash or underscore.
const (
	varRand8   = "$RAND8"
	varAutoNum = "$AUTONUM"
	rand8Len   = 8
	// rand8Alphabet has 16 symbols, so each random nibble maps without bias.
	rand8Alphabet = "0123456789ABCDEF"
	// nameWorstNum is the $AUTONUM value used to check a template: two digits.
	nameWorstNum = 99
	// maxDeviceCount is the most names one batch may ask for.
	maxDeviceCount = 20
	// nameSearchLimit bounds the search for a free $AUTONUM or suffix.
	nameSearchLimit = 100000
)

// nameRandom is where newRand8 reads its random bytes. Tests replace it.
var nameRandom io.Reader = rand.Reader

// newRand8 returns 8 random characters from 0-9 and A-F.
func newRand8() (string, error) {
	buf := make([]byte, rand8Len)
	if _, err := io.ReadFull(nameRandom, buf); err != nil {
		return "", err
	}
	var b strings.Builder
	for _, c := range buf {
		b.WriteByte(rand8Alphabet[c&0x0F])
	}
	return b.String(), nil
}

// effectiveNameTemplate returns the template to use: a blank one means $RAND8.
func effectiveNameTemplate(tpl string) string {
	if strings.TrimSpace(tpl) == "" {
		return varRand8
	}
	return tpl
}

// expandNameTemplate substitutes $RAND8 with rand8 and $AUTONUM with num.
func expandNameTemplate(tpl string, num int, rand8 string) string {
	return strings.NewReplacer(varRand8, rand8, varAutoNum, strconv.Itoa(num)).Replace(tpl)
}

// hasNameVariable reports whether tpl uses $RAND8 or $AUTONUM.
func hasNameVariable(tpl string) bool {
	return strings.Contains(tpl, varRand8) || strings.Contains(tpl, varAutoNum)
}

// isVariableChar reports whether c can be part of a variable name after "$".
func isVariableChar(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
}

// isNameChar reports whether c is allowed in a device name.
func isNameChar(c byte) bool {
	return isVariableChar(c) || c == '_' || c == '-'
}

// validateNameTemplate answers 400 for a template that is not usable: an
// unknown $VARIABLE (a typo such as $AUTONUMBER, or a "$" in "cost$5"), a
// character a device name can't have, or a worst-case name that is too long.
// Worst case means $RAND8 as FFFFFFFF and $AUTONUM as 99.
func validateNameTemplate(tpl string) error {
	tpl = effectiveNameTemplate(tpl)
	for i := 0; i < len(tpl); i++ {
		if tpl[i] != '$' {
			continue
		}
		j := i + 1
		for j < len(tpl) && isVariableChar(tpl[j]) {
			j++
		}
		if name := tpl[i+1 : j]; name != varRand8[1:] && name != varAutoNum[1:] {
			return httpError(http.StatusBadRequest, "unknown name variable %s (use %s or %s)", tpl[i:j], varRand8, varAutoNum)
		}
		i = j - 1
	}
	literal := strings.NewReplacer(varRand8, "", varAutoNum, "").Replace(tpl)
	for i := 0; i < len(literal); i++ {
		if !isNameChar(literal[i]) {
			return httpError(http.StatusBadRequest, "name template can only contain letters, digits, dash, underscore, $RAND8 and $AUTONUM")
		}
	}
	worst := expandNameTemplate(tpl, nameWorstNum, strings.Repeat("F", rand8Len))
	if !deviceNameRE.MatchString(worst) {
		return httpError(http.StatusBadRequest, "name template is too long: a name is at most 40 characters ($RAND8 takes 8, $AUTONUM 2)")
	}
	return nil
}

// allocDeviceNames returns count unique device names for tpl. Each name takes
// the lowest free $AUTONUM from 1 (if the template has one) and a fresh rand8
// (if it has $RAND8). A name that is taken, or already chosen in this batch,
// gets "-1", "-2", ... appended. taken reports names already in use. rand8 is
// only called when the template has $RAND8; nil means newRand8.
func allocDeviceNames(tpl string, count int, taken func(string) bool, rand8 func() (string, error)) ([]string, error) {
	if count < 1 || count > maxDeviceCount {
		return nil, httpError(http.StatusBadRequest, "count must be 1 to %d", maxDeviceCount)
	}
	tpl = effectiveNameTemplate(tpl)
	if err := validateNameTemplate(tpl); err != nil {
		return nil, err
	}
	if taken == nil {
		taken = func(string) bool { return false }
	}
	if rand8 == nil {
		rand8 = newRand8
	}
	needRand := strings.Contains(tpl, varRand8)
	autoNum := strings.Contains(tpl, varAutoNum)

	chosen := make(map[string]bool, count)
	free := func(name string) bool { return !chosen[name] && !taken(name) }
	names := make([]string, 0, count)
	for len(names) < count {
		r := ""
		if needRand {
			s, err := rand8()
			if err != nil {
				return nil, err
			}
			r = s
		}
		var name string
		if autoNum {
			for num := 1; ; num++ {
				if num > nameSearchLimit {
					return nil, httpError(http.StatusBadRequest, "could not find a free name")
				}
				cand := expandNameTemplate(tpl, num, r)
				if !deviceNameRE.MatchString(cand) {
					return nil, httpError(http.StatusBadRequest, "could not find a free name")
				}
				if free(cand) {
					name = cand
					break
				}
			}
		} else {
			name = expandNameTemplate(tpl, 0, r)
		}
		base := name
		for suffix := 1; !free(name); suffix++ {
			if suffix > nameSearchLimit {
				return nil, httpError(http.StatusBadRequest, "could not find a free name")
			}
			name = base + "-" + strconv.Itoa(suffix)
			if !deviceNameRE.MatchString(name) {
				return nil, httpError(http.StatusBadRequest, "could not find a free name")
			}
		}
		chosen[name] = true
		names = append(names, name)
	}
	return names, nil
}
