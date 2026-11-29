package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/mdopp/archiv/apps/archiv/tresor"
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

// The box's model cleans the titles too (owner 2026-11-29: „nur
// Gruppennamen und Mitgliederzahl“): while the vault is open and
// „Fürs Telefonbuch“ is granted, each titled group chat she shares with
// two or more of her own phone contacts goes to the household model with
// its member count and nothing else, gruppenSchub at a time, the lease
// asked before each request; no member's name, no message, no id (i is
// the place in the request). The model may only take words away: an
// answer that adds one, is longer than gruppeNameMax or no group's name
// falls back to the rule, and so does one less sure than modellSicher.
// What it answered is kept per group in the vault
// (umfeld/gruppennamen.json) with the title's hash, so no title is sent
// twice and a changed title is read again; nothing of a title or an
// answer is logged.

const (
	gruppenSchub     = 10 // titles in one request (the answer's tokens, modellAntwort)
	gruppennamenTakt = 5 * time.Minute
)

var fachGruppennamen = Fach{tresor.Beziehungen, "umfeld/gruppennamen.json"}

// gruppenNamensLesung is what was read of one group's title: its hash,
// the name ("" none), from the model or the rule, when.
type gruppenNamensLesung struct {
	Hash   string    `json:"h"`
	Name   string    `json:"n,omitempty"`
	Quelle string    `json:"q"`
	Am     time.Time `json:"am"`
}

func titelHash(t string) string { h := sha256.Sum256([]byte(t)); return hex.EncodeToString(h[:8]) }

// gruppennamenLaden are the model's names of the groups gs whose title
// it read as it is now, by conversation id.
func gruppennamenLaden(innen Innen, gs []netzGespraech) map[string]string {
	gl, out := map[string]gruppenNamensLesung{}, map[string]string{}
	innen.jsonLesen(fachGruppennamen, &gl)
	for _, g := range gs {
		if l, da := gl[g.ID]; da && l.Hash == titelHash(g.Titel) && l.Quelle == quelleModell {
			out[g.ID] = l.Name
		}
	}
	return out
}

// gruppenNamenSystem is the model's instruction, the same for every request.
const gruppenNamenSystem = `Du räumst Namen von Gruppen-Chats auf, damit sie als Gruppe im Telefonbuch taugen. ` +
	`Entferne Emojis, Jahreszahlen, Schmuckzeichen und Füllwörter wie „Gruppe“ oder „Chat“; erfinde nichts dazu, ändere kein Wort. ` +
	`Antworte nur mit JSON: {"namen":[{"i":1,"name":"Kita Sonnenschein","sicher":0.9}]}. Gib "name":"" wenn der Name nichts über die Gruppe sagt.`

// namenWache: the model's name for titel only takes words away (or spells
// out a shortened one, „Fam.“ → „Familie“) and can be a group.
func namenWache(name, titel string) bool {
	if name == "" {
		return true
	}
	if !gruppeForm(name) {
		return false
	}
	roh := strings.Fields(titel)
	for _, w := range strings.Fields(name) {
		k := klar(w)
		if k != "" && !slices.ContainsFunc(roh, func(r string) bool {
			kurz := strings.HasSuffix(r, ".") && len(klar(r)) >= 2 // „Fam.“
			return klar(r) == k || kurz && strings.HasPrefix(k, klar(r))
		}) {
			return false
		}
	}
	return true
}

// namenLesung is the model's name for one title and how sure it is.
type namenLesung struct {
	Name   string
	Sicher float64
}

// namenAntwortLesen reads the model's answer for n titles strictly: i
// from 1 to n, each once; false when it is not that.
func namenAntwortLesen(s string, n int) (map[int]namenLesung, bool) {
	s = strings.TrimSpace(s)
	if rest, ok := strings.CutPrefix(s, "```"); ok {
		s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(strings.TrimPrefix(rest, "json")), "```"))
	}
	var a struct {
		Namen []struct {
			I      int     `json:"i"`
			Name   *string `json:"name"`
			Sicher float64 `json:"sicher"`
		} `json:"namen"`
	}
	if json.Unmarshal([]byte(s), &a) != nil {
		return nil, false
	}
	out := map[int]namenLesung{}
	for _, x := range a.Namen {
		if _, doppelt := out[x.I]; doppelt || x.I < 1 || x.I > n || x.Name == nil {
			return nil, false
		}
		out[x.I] = namenLesung{strings.Join(strings.Fields(*x.Name), " "), x.Sicher}
	}
	return out, true
}

// gruppennamenZuLesen are the groups of s to send: two or more of her own
// contacts in them, no word of hers for them, their title not read yet.
func gruppennamenZuLesen(s telefonbuchSicht, gl map[string]gruppenNamensLesung) (out []netzGespraech) {
	for _, g := range s.gruppen {
		eigene := 0
		for _, k := range g.Wer {
			if strings.HasPrefix(k, "privat/") && !s.nie[k] {
				eigene++
			}
		}
		if l, da := gl[g.ID]; eigene >= 2 && s.eigen[g.ID] == "" && (!da || l.Hash != titelHash(g.Titel)) {
			out = append(out, g)
		}
	}
	return out
}

// gruppennamenRunde sends the titles to read, gruppenSchub at a time, the
// lease asked before each; each answer is kept at once. The model taken
// or silent, or the vault closing: it stops, the rest waits.
func (u *Umfeld) gruppennamenRunde(ctx context.Context, innen Innen) {
	n := u.NetzFuer(innen)
	if !u.Modell.eingerichtet() || n == nil || !innen.darf(tresor.Beziehungen, tresor.Schreiben) {
		return
	}
	gl := map[string]gruppenNamensLesung{}
	innen.jsonLesen(fachGruppennamen, &gl)
	zuLesen, gelesen, grund := gruppennamenZuLesen(n.telefonbuchSicht(), gl), 0, ""
	for i := 0; i < len(zuLesen) && grund == "" && ctx.Err() == nil; i += gruppenSchub {
		schub := zuLesen[i:min(len(zuLesen), i+gruppenSchub)]
		var frage []map[string]any
		for j, g := range schub {
			frage = append(frage, map[string]any{"i": j + 1, "titel": g.Titel, "mitglieder": g.Groesse})
		}
		b, _ := json.Marshal(frage)
		modell, err := u.Modell.frei(ctx)
		if err == nil {
			var antwort string
			if antwort, err = u.Modell.fragen(ctx, modell, gruppenNamenSystem, string(b)); err == nil {
				as, _ := namenAntwortLesen(antwort, len(schub))
				for j, g := range schub {
					l := gruppenNamensLesung{Hash: titelHash(g.Titel), Name: gruppenNameRegel(g.Titel), Quelle: quelleRegel, Am: u.now()}
					if a, da := as[j+1]; da && a.Sicher >= modellSicher && namenWache(a.Name, g.Titel) {
						l.Name, l.Quelle = a.Name, quelleModell
					}
					gl[g.ID] = l
				}
				gelesen += len(schub)
				err = innen.jsonSchreiben(fachGruppennamen, gl)
			}
		}
		if err != nil {
			grund = err.Error()
		}
	}
	if grund != "" && ctx.Err() == nil {
		log.Printf("archiv: Fürs Telefonbuch: Gruppennamen warten auf eine spätere Runde: %s", grund)
	}
	if gelesen > 0 {
		log.Printf("archiv: Fürs Telefonbuch: %d Gruppennamen vom Modell der Box gelesen", gelesen)
	}
}

// gruppennamenLauf reads the titles while the vault is open, with the
// program's own key, every gruppennamenTakt (a round with nothing new
// asks nothing).
func (u *Umfeld) gruppennamenLauf(ctx context.Context, innen Innen) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(gruppennamenTakt):
		}
		u.gruppennamenRunde(ctx, innen)
	}
}
