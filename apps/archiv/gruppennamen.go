package main

import (
	"regexp"
	"strings"
	"unicode"
)

// Group names for the phone book (owner 2026-11-29, „Fürs Telefonbuch“):
// a chat's title cleaned into a name a phone's contact group can carry.
// The rule here is pure Go and the fallback for every title; nothing of a
// title is logged.

const gruppeNameMax = 40 // characters of a suggested group name

var (
	jahrSpanne = regexp.MustCompile(`\b(19|20)\d\d\s*[/–-]\s*(\d\d|(19|20)\d\d)\b`)
	jahrZahl   = regexp.MustCompile(`\b(19|20)\d\d\b`)
	jahrKurz   = regexp.MustCompile(`(^|\s)['’]\d\d\b`)
	nurZahl    = regexp.MustCompile(`^[\d\s]*$`)
)

// schmuckZeichen are the separators a title wears at its ends or twice.
const schmuckZeichen = "-–—|·:_*~."

// schmuck: r is an emoji's or a decoration's rune, never a letter's.
func schmuck(r rune) bool {
	switch {
	case unicode.In(r, unicode.So, unicode.Sk, unicode.Me):
		return true
	case r == '︎' || r == '️' || r == '‍':
		return true
	}
	return r >= 0x1F1E6 && r <= 0x1F1FF || r >= 0x1F3FB && r <= 0x1F3FF
}

// gruppenNameRegel is a chat's title as a phone-book group: without
// emojis, years and seasons, decorations at the ends and doubled; "" when
// nothing is left that names a group (only digits, one character) or it
// is no group's name (gruppeForm).
func gruppenNameRegel(titel string) string {
	s := strings.Map(func(r rune) rune {
		if schmuck(r) {
			return ' '
		}
		return r
	}, titel)
	s = jahrSpanne.ReplaceAllString(s, " ")
	s = jahrZahl.ReplaceAllString(s, " ")
	s = jahrKurz.ReplaceAllString(s, "$1 ")
	var ws []string
	for _, w := range strings.Fields(s) {
		if strings.Trim(w, schmuckZeichen) == "" && len(ws) > 0 && strings.Trim(ws[len(ws)-1], schmuckZeichen) == "" {
			continue // a separator after a separator
		}
		ws = append(ws, w)
	}
	s = strings.Trim(strings.Join(ws, " "), schmuckZeichen+" ")
	if len([]rune(s)) < 2 || nurZahl.MatchString(s) || !gruppeForm(s) {
		return ""
	}
	return s
}

// gruppeForm: g can be a contact group on the phone and in Homes (homes
// haushalt.GruppeKorrektur): one line of at most gruppeNameMax characters,
// no control character, no markup, no comma (CATEGORIES' separator),
// not Homes' „Firma“.
func gruppeForm(g string) bool {
	return eineZeile(g) && len([]rune(g)) <= gruppeNameMax && !strings.Contains(g, ",") && !strings.EqualFold(g, "Firma")
}

// eineZeile: s is what Homes takes as a value (homes uebernahme gueltig):
// not empty, one line without spaces at its ends or doubled, no control
// character, no markup.
func eineZeile(s string) bool {
	return s != "" && s == strings.Join(strings.Fields(s), " ") && !strings.ContainsFunc(s, unicode.IsControl) && !strings.ContainsAny(s, `<>"`)
}
