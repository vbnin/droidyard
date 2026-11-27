package server

import (
	"bytes"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

// nameErrStatus returns the HTTP status carried by err, or 0 if it has none.
func nameErrStatus(err error) int {
	var ae *apiError
	if errors.As(err, &ae) {
		return ae.status
	}
	return 0
}

// takenSet returns a taken function for the given names.
func takenSet(names ...string) func(string) bool {
	set := map[string]bool{}
	for _, n := range names {
		set[n] = true
	}
	return func(name string) bool { return set[name] }
}

// randSeq returns a rand8 function that yields vals in order and fails when
// they run out, so a test notices extra calls.
func randSeq(vals ...string) func() (string, error) {
	i := 0
	return func() (string, error) {
		if i >= len(vals) {
			return "", errors.New("rand8 called more often than expected")
		}
		i++
		return vals[i-1], nil
	}
}

// noRand fails if it is called. Plain templates must not draw a random value.
func noRand() (string, error) {
	return "", errors.New("rand8 called for a template without $RAND8")
}

func TestExpandNameTemplate(t *testing.T) {
	cases := []struct {
		name  string
		tpl   string
		num   int
		rand8 string
		want  string
	}{
		{"plain", "pixel", 5, "", "pixel"},
		{"autonum", "pixel-$AUTONUM", 3, "", "pixel-3"},
		{"rand8", "$RAND8", 0, "3F9A01BC", "3F9A01BC"},
		{"both", "$RAND8-$AUTONUM", 12, "3F9A01BC", "3F9A01BC-12"},
		{"repeated", "$AUTONUM_$AUTONUM", 7, "", "7_7"},
		{"empty rand8", "x$RAND8y", 0, "", "xy"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := expandNameTemplate(c.tpl, c.num, c.rand8); got != c.want {
				t.Fatalf("expandNameTemplate(%q, %d, %q) = %q, want %q", c.tpl, c.num, c.rand8, got, c.want)
			}
		})
	}
}

func TestHasNameVariable(t *testing.T) {
	for tpl, want := range map[string]bool{
		"":               false,
		"pixel":          false,
		"pixel-$AUTONUM": true,
		"$RAND8":         true,
		"dev_$AUTO":      false,
		"dev_$RAND8_x":   true,
	} {
		if got := hasNameVariable(tpl); got != want {
			t.Errorf("hasNameVariable(%q) = %v, want %v", tpl, got, want)
		}
	}
}

func TestValidateNameTemplate(t *testing.T) {
	ok := []string{
		"",
		"   ",
		"$RAND8",
		"pixel-$AUTONUM",
		"dev_$RAND8_$AUTONUM",
		"$RAND8_test",
		"$RAND8-$AUTONUM",
		strings.Repeat("a", 40),
		strings.Repeat("a", 32) + "$RAND8",
		strings.Repeat("a", 38) + "$AUTONUM",
	}
	for _, tpl := range ok {
		if err := validateNameTemplate(tpl); err != nil {
			t.Errorf("validateNameTemplate(%q) = %v, want nil", tpl, err)
		}
	}

	bad := []string{
		"$AUTONUMBER",     // typo: would otherwise become $AUTONUM + "BER"
		"$autonum",        // variables are case-sensitive
		"$RAND",           // unknown variable
		"$FOO",            // unknown variable
		"$RAND8x",         // a variable must end where its name ends
		"cost$5",          // "$" is never allowed in a name
		"x$",              // a bare "$"
		"pixel $AUTONUM",  // space
		"a/b$AUTONUM",     // slash
		"pixel.$AUTONUM",  // dot
		"dev$AUTONUM@lab", // @
		strings.Repeat("a", 41),
		strings.Repeat("a", 33) + "$RAND8",
		strings.Repeat("a", 39) + "$AUTONUM",
	}
	for _, tpl := range bad {
		err := validateNameTemplate(tpl)
		if err == nil {
			t.Errorf("validateNameTemplate(%q) = nil, want an error", tpl)
			continue
		}
		if got := nameErrStatus(err); got != http.StatusBadRequest {
			t.Errorf("validateNameTemplate(%q) status = %d, want 400 (%v)", tpl, got, err)
		}
	}
}

func TestAllocDeviceNames(t *testing.T) {
	long40 := strings.Repeat("a", 40)
	cases := []struct {
		name   string
		tpl    string
		count  int
		taken  func(string) bool
		rand8  func() (string, error)
		want   []string
		status int // non-zero: expect an error with this status
		msg    string
	}{
		{name: "plain name, count 3", tpl: "name", count: 3, rand8: noRand,
			want: []string{"name", "name-1", "name-2"}},
		{name: "plain name taken", tpl: "name", count: 1, taken: takenSet("name"), rand8: noRand,
			want: []string{"name-1"}},
		{name: "plain name, first two taken", tpl: "name", count: 1, taken: takenSet("name", "name-1"), rand8: noRand,
			want: []string{"name-2"}},
		{name: "plain name taken, count 2", tpl: "name", count: 2, taken: takenSet("name"), rand8: noRand,
			want: []string{"name-1", "name-2"}},
		{name: "plain name, count 20", tpl: "name", count: 20, rand8: noRand,
			want: []string{"name", "name-1", "name-2", "name-3", "name-4", "name-5", "name-6", "name-7", "name-8", "name-9",
				"name-10", "name-11", "name-12", "name-13", "name-14", "name-15", "name-16", "name-17", "name-18", "name-19"}},
		{name: "autonum skips taken numbers", tpl: "pixel-$AUTONUM", count: 3, taken: takenSet("pixel-1", "pixel-3"), rand8: noRand,
			want: []string{"pixel-2", "pixel-4", "pixel-5"}},
		{name: "autonum from 1", tpl: "pixel-$AUTONUM", count: 2, rand8: noRand,
			want: []string{"pixel-1", "pixel-2"}},
		{name: "rand8 per name", tpl: "dev-$RAND8", count: 2, rand8: randSeq("0000000A", "0000000B"),
			want: []string{"dev-0000000A", "dev-0000000B"}},
		{name: "rand8 duplicate gets -1", tpl: "dev-$RAND8", count: 2, rand8: randSeq("DEADBEEF", "DEADBEEF"),
			want: []string{"dev-DEADBEEF", "dev-DEADBEEF-1"}},
		{name: "rand8 taken gets suffix, no reroll", tpl: "dev-$RAND8", count: 1, taken: takenSet("dev-AAAAAAAA"),
			rand8: randSeq("AAAAAAAA"), want: []string{"dev-AAAAAAAA-1"}},
		{name: "blank template is rand8", tpl: "  ", count: 2, rand8: randSeq("1234ABCD", "FFFF0000"),
			want: []string{"1234ABCD", "FFFF0000"}},
		{name: "rand8 and autonum together", tpl: "$RAND8-$AUTONUM", count: 2, rand8: randSeq("AAAAAAAA", "BBBBBBBB"),
			want: []string{"AAAAAAAA-1", "BBBBBBBB-1"}},
		{name: "count 0", tpl: "name", count: 0, rand8: noRand, status: http.StatusBadRequest, msg: "count must be 1 to 20"},
		{name: "count 21", tpl: "name", count: 21, rand8: noRand, status: http.StatusBadRequest, msg: "count must be 1 to 20"},
		{name: "bad template", tpl: "$AUTONUMBER", count: 1, rand8: noRand, status: http.StatusBadRequest, msg: "unknown name variable"},
		{name: "suffix would exceed 40", tpl: long40, count: 1, taken: takenSet(long40), rand8: noRand,
			status: http.StatusBadRequest, msg: "could not find a free name"},
		{name: "rand8 error is returned", tpl: "dev-$RAND8", count: 1,
			rand8:  func() (string, error) { return "", errors.New("entropy gone") },
			status: 0, msg: "entropy gone"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := allocDeviceNames(c.tpl, c.count, c.taken, c.rand8)
			if c.msg != "" {
				if err == nil {
					t.Fatalf("allocDeviceNames: got %v, want an error containing %q", got, c.msg)
				}
				if c.status != 0 && nameErrStatus(err) != c.status {
					t.Fatalf("status = %d, want %d (%v)", nameErrStatus(err), c.status, err)
				}
				if !strings.Contains(err.Error(), c.msg) {
					t.Fatalf("error %q does not contain %q", err.Error(), c.msg)
				}
				return
			}
			if err != nil {
				t.Fatalf("allocDeviceNames: unexpected error %v", err)
			}
			if strings.Join(got, ",") != strings.Join(c.want, ",") {
				t.Fatalf("allocDeviceNames = %q, want %q", got, c.want)
			}
		})
	}
}

func TestNameRand8FromReader(t *testing.T) {
	old := nameRandom
	t.Cleanup(func() { nameRandom = old })

	// Each byte's low nibble picks one character: 00->0, 0F->F, 10->0, 1F->F,
	// A5->5, 5A->A, FF->F, 37->7.
	nameRandom = bytes.NewReader([]byte{0x00, 0x0F, 0x10, 0x1F, 0xA5, 0x5A, 0xFF, 0x37})
	got, err := newRand8()
	if err != nil {
		t.Fatalf("newRand8: %v", err)
	}
	if got != "0F0F5AF7" {
		t.Fatalf("newRand8 = %q, want 0F0F5AF7", got)
	}

	nameRandom = bytes.NewReader([]byte{1, 2, 3})
	if _, err := newRand8(); err == nil {
		t.Fatal("newRand8 with a short reader: want an error")
	}
}

func TestNameRand8Format(t *testing.T) {
	old := nameRandom
	t.Cleanup(func() { nameRandom = old })
	nameRandom = bytes.NewReader(bytes.Repeat([]byte{0x9C, 0x3E, 0xA1, 0x77}, 8)) // 4 draws of 8 bytes
	re := regexp.MustCompile(`^[0-9A-F]{8}$`)
	for i := 0; i < 4; i++ {
		got, err := newRand8()
		if err != nil {
			t.Fatalf("newRand8: %v", err)
		}
		if !re.MatchString(got) {
			t.Fatalf("newRand8 = %q, want 8 characters from 0-9 and A-F", got)
		}
	}
}
