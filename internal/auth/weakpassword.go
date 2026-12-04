package auth

// Weak passwords: NIST 800-63B asks to refuse passwords that are commonly used,
// repeated or sequential characters, and ones derived from the username. The
// list below is a built-in selection, not a breach corpus: since a password has
// at least MinPasswordLen characters, what matters is the base word and its
// decorations ("Password2024!"), runs and keyboard walks.
//
// The rules apply only when a password is set. A password that was accepted by
// an older release keeps working.

import (
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	errPasswordCommon   = errors.New("this password is too common or too simple; use a longer, less predictable one")
	errPasswordUsername = errors.New("password must not contain your username")
)

// minNameInPassword is the shortest username that a password may not contain.
// A shorter one ("al") would rule out unrelated passwords.
const minNameInPassword = 3

// commonBases are words that make a weak password when nothing but digits and
// punctuation stand around them, or when they are repeated.
var commonBases = wordSet(`
password passwd passw0rd p@ssword p@ssw0rd secret letmein welcome admin
administrator root toor user guest default changeme change login access
qwerty qwertyuiop qwertz azerty asdfgh asdfghjkl zxcvbn zxcvbnm qazwsx
iloveyou ilovegod sunshine princess dragon monkey master shadow superman
batman football baseball basketball soccer hockey michael jennifer jessica
charlie jordan hunter ranger buster thomas tigger robert andrew daniel
whatever trustno1 freedom starwars computer internet service server
kubernetes kube cluster devops sysadmin operator database oracle mysql
postgres redis docker linux ubuntu windows apple google microsoft amazon
company office summer winter spring autumn january february march april
june july august september october november december monday friday
letmeinplease welcomehome mypassword newpassword mysecret temporary temp
test testing demo sample example abc abcd abcdef abcdefg abcdefgh
hello helloworld loveyou lovely flower cheese cookie banana orange
passwordpassword adminadmin rootroot qwerty123 qwe123 1q2w3e4r 1qaz2wsx
k9w k9s passphrase
`)

// commonPasswords are whole passwords of at least MinPasswordLen characters
// that appear at the top of public lists and are not caught by the rules below.
var commonPasswords = wordSet(`
1q2w3e4r5t6y 1qaz2wsx3edc 1qazxsw23edc q1w2e3r4t5y6 qwerty123456
qwertyuiop123 123456qwerty 123qweasdzxc zaq12wsxcde3 iloveyou1234
letmein12345 welcome12345 adminadmin123 correcthorsebatterystaple
thequickbrownfox 123456789abc abc123456789 aa1234567890 password12345
passw0rd1234 p@ssw0rd1234 changeme1234 trustno1trustno1 monkey123456
dragon123456 iloveyouforever iloveyou123456 football123456
`)

// keyboardRows are the runs a keyboard walk follows.
var keyboardRows = []string{
	"abcdefghijklmnopqrstuvwxyz",
	"0123456789",
	"qwertyuiopasdfghjklzxcvbnm",
	"qwertyuiop",
	"asdfghjkl",
	"zxcvbnm",
	"qazwsxedcrfvtgbyhnujmikolp",
	"1qaz2wsx3edc4rfv5tgb6yhn7ujm8ik9ol0p",
	"1q2w3e4r5t6y7u8i9o0p",
}

func wordSet(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

// weakPassword refuses a password that contains the username, is common, or
// is a run, a walk or a repetition. username may be empty.
func weakPassword(username, pw string) error {
	low := strings.ToLower(pw)
	name := strings.ToLower(username)
	if name != "" && (low == name || utf8.RuneCountInString(name) >= minNameInPassword && strings.Contains(low, name)) {
		return errPasswordUsername
	}
	// The same name with its separators left out ("auth-weak3" in "authweak3").
	if n := alnum(name); len(n) >= minNameInPassword+3 && strings.Contains(alnum(low), n) {
		return errPasswordUsername
	}
	if commonPassword(low) {
		return errPasswordCommon
	}
	return nil
}

// commonPassword takes the password in lower case.
func commonPassword(low string) bool {
	plain := alnum(low)
	if commonPasswords[low] || commonPasswords[plain] {
		return true
	}
	// Fewer than five different characters.
	var seen []rune
	for _, r := range low {
		if !slices.Contains(seen, r) {
			if seen = append(seen, r); len(seen) >= 5 {
				break
			}
		}
	}
	if len(seen) < 5 {
		return true
	}
	for _, s := range []string{low, plain} {
		if s == "" {
			continue
		}
		// A common word with only digits and punctuation around it.
		core := strings.TrimFunc(s, func(r rune) bool { return !unicode.IsLetter(r) })
		if commonBases[core] || commonBases[s] || commonBases[alnum(core)] {
			return true
		}
		if repeated(s) || walk(s) {
			return true
		}
	}
	return false
}

// repeated reports whether s is one short or common piece, several times over.
func repeated(s string) bool {
	for n := 1; n <= len(s)/2; n++ {
		if len(s)%n != 0 || strings.Repeat(s[:n], len(s)/n) != s {
			continue
		}
		unit := s[:n]
		core := strings.TrimFunc(unit, func(r rune) bool { return !unicode.IsLetter(r) })
		return n <= 6 || commonBases[unit] || commonBases[core] || walk(unit)
	}
	return false
}

// walk reports whether s runs along one of the keyboardRows, in either
// direction, possibly more than once around.
func walk(s string) bool {
	for _, row := range keyboardRows {
		long := strings.Repeat(row, len(s)/len(row)+2)
		if strings.Contains(long, s) || strings.Contains(reverse(long), s) {
			return true
		}
	}
	return false
}

func reverse(s string) string {
	b := []byte(s)
	slices.Reverse(b)
	return string(b)
}

func alnum(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, s)
}
