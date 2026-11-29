package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/mdopp/archiv/apps/archiv/tresor"
)

// The Telefonbuch tab (owner 2026-11-29, „Fürs Telefonbuch“): the
// suggestions of telefonbuch_vorschlag.go in three folded sections —
// Gruppen, Kennengelernt über, Zusatz — in one plain form (no script
// needed; telSkript counts the ticks and sends them in one request). Only the
// person's tap in her own open archive sends anything (owner 2026-11-10:
// the tap is her consent): the lines go server to server to Homes' own
// port (ARCHIV_HOMES_INTERN, never the browser, never Caddy), signed with
// her archive secret, and Homes keeps each as a decided correction for
// her phones, which write it (homes internal/uebernahme/telefonbuch.go):
//
//	POST <ARCHIV_HOMES_INTERN>/intern/telefonbuch, form d, s
//	d = base64url(JSON {"person", "am", "nonce", "zeilen": [{"uid", "name", "art", "vorher", "nachher"}]}), no padding
//	s = base64url(HMAC-SHA256(ARCHIV_HOMES_SECRET, "archiv-telefonbuch-1." + d)), no padding
//
// At most telefonbuchPaket lines a packet, each packet a new nonce. Homes
// answers each line's stand; a line is kept as taken only on angenommen
// or schon, every other stand is said on its row and it stays a
// suggestion. What she took and refused stays in the vault
// (umfeld/telefonbuch.json) with what was sent, so a suggestion never
// returns and Rückgängig sends the reverse: the phone undoes it (owner
// 2026-11-29). No reason, message, number or member list leaves.

const (
	telefonbuchPfad      = "/tresor/telefonbuch"
	telefonbuchTabPfad   = "/tresor?tab=telefonbuch"
	telefonbuchVersion   = "archiv-telefonbuch-1."
	telefonbuchHomesPfad = "/intern/telefonbuch"

	saysTelefonbuchWozu    = "Was du übernimmst, geht an Homes und von dort auf dein Telefon. Warum etwas vorgeschlagen wird, bleibt in deinem Archiv."
	saysTelefonbuchFrei    = "„Fürs Telefonbuch“ hast du beim Öffnen nicht freigegeben: Nichts wird gelesen und nichts geht an Homes. Schließ das Archiv ab und öffne es mit dem Haken bei „Fürs Telefonbuch“."
	saysTelefonbuchLeer    = "Gerade gibt es nichts fürs Telefonbuch. Neue Vorschläge kommen, wenn dein Archiv dein Umfeld neu rechnet."
	saysTelefonbuchNetz    = "Vorschläge fürs Telefonbuch kommen, sobald dein Archiv dein Umfeld gerechnet hat."
	saysTelefonbuchZu      = "Das Archiv ist abgeschlossen: Nichts wurde übertragen. Öffne es, dann geht es weiter."
	saysTelefonbuchHomes   = "Homes ist mit deinem Archiv nicht verbunden – nichts wurde geändert. Sag dem Admin Bescheid."
	saysTelefonbuchWeg     = "Homes antwortet nicht – nichts wurde geändert. Versuch es später noch einmal."
	saysTelefonbuchZeit    = "Homes antwortet nicht rechtzeitig – nichts wurde geändert. Versuch es später noch einmal."
	saysTelefonbuchHalb    = "Das Archiv wurde abgeschlossen, bevor alles übertragen war: Der Rest ist nicht übertragen."
	saysTelefonbuchZurueck = "Zurückgenommen · dein Telefon macht es rückgängig"
	saysTelefonbuchVorbei  = "Das ist schon erledigt."
	saysTelefonbuchNichts  = "Nichts ausgewählt: Hak an, was auf dein Telefon soll."

	saysTelefonbuchNichtGefunden = "Keine Gruppe und kein Kontakt passt zu deiner Suche."
)

// telefonbuchPaket is how many lines go in one packet (homes uebernahme.TelefonbuchZeilen).
var telefonbuchPaket = 200

var telefonbuchMeldungen = map[string]string{"homes": saysTelefonbuchHomes, "weg": saysTelefonbuchWeg, "zeit": saysTelefonbuchZeit,
	"zurueck": saysTelefonbuchZurueck, "vorbei": saysTelefonbuchVorbei, "nichts": saysTelefonbuchNichts}

// Homes' stands of a line, in German for its row.
var telStandText = map[string]string{
	"angenommen": "dein Telefon trägt es ein", "schon": "steht schon so auf deinem Telefon", "geaendert": "auf dem Telefon inzwischen geändert",
	"wartet": "eine Änderung daran wartet schon auf dein Telefon", "weg": "nicht mehr in deinem Telefonbuch",
	"ungueltig": "so nimmt Homes es nicht an", "fehler": "Homes hat es nicht gespeichert, versuch es noch einmal",
}

const (
	telGenommen = "genommen" // Homes took it (angenommen or schon)
	telNein     = "nein"     // she refused it: never suggested again
	telVersucht = "versucht" // Homes did not take it; the row says why, it stays a suggestion
)

// telEntscheid is what the vault keeps of a suggestion she tapped: what,
// the line as sent (Rückgängig sends its reverse), Homes' stand, the tap.
type telEntscheid struct {
	Was     string       `json:"was"`
	Zeile   telefonZeile `json:"zeile"`
	Stand   string       `json:"stand,omitempty"`
	Zurueck string       `json:"zurueck,omitempty"` // Homes' stand of a take-back that did not go through
	Tap     string       `json:"tap,omitempty"`
	Am      time.Time    `json:"am"`
}

var fachTelefonbuch = Fach{tresor.Beziehungen, "umfeld/telefonbuch.json"}

// id names a suggestion for what she decided: the same kind, card and value.
func (v telVorschlag) id() string {
	return v.Zeile.Art + "|" + v.Zeile.UID + "|" + klar(v.Zeile.Nachher)
}

// alle are the suggestions one after the other.
func (t telefonVorschlaege) alle() (out []telVorschlag) {
	for _, g := range t.Gruppen {
		out = append(out, g.Mitglieder...)
	}
	out = append(out, t.Ueber...)
	for _, v := range t.Zusatz {
		out = append(out, v.Zeilen...)
	}
	return out
}

// ohne are t without what she took or refused; a section left empty goes
// (a group only shown stays).
func (t telefonVorschlaege) ohne(es map[string]telEntscheid) telefonVorschlaege {
	weg := func(v telVorschlag) bool { e, da := es[v.id()]; return da && e.Was != telVersucht }
	t.Gruppen = slices.DeleteFunc(t.Gruppen, func(g telGruppenVorschlag) bool {
		return len(g.Mitglieder) > 0 && !slices.ContainsFunc(g.Mitglieder, func(v telVorschlag) bool { return !weg(v) })
	})
	for i := range t.Gruppen {
		t.Gruppen[i].Mitglieder = slices.DeleteFunc(t.Gruppen[i].Mitglieder, weg)
	}
	t.Ueber = slices.DeleteFunc(t.Ueber, weg)
	for i := range t.Zusatz {
		t.Zusatz[i].Zeilen = slices.DeleteFunc(t.Zusatz[i].Zeilen, weg)
	}
	t.Zusatz = slices.DeleteFunc(t.Zusatz, func(v telVettern) bool { return len(v.Zeilen) == 0 })
	return t
}

// telefonbuchFrei: the program may read what it suggests from and keep what she decided.
func telefonbuchFrei(innen Innen) bool {
	return innen.auf() && innen.darf(tresor.Kontakte, tresor.Lesen) && innen.darf(tresor.Beziehungen, tresor.Lesen)
}

// telefonbuchStand are the open suggestions and her decisions, read with
// innen's key; false without a net or the grant.
func (w *Web) telefonbuchStand(innen Innen) (telefonVorschlaege, map[string]telEntscheid, bool) {
	es := map[string]telEntscheid{}
	if !telefonbuchFrei(innen) {
		return telefonVorschlaege{}, es, false
	}
	n := w.Umfeld.NetzFuer(innen)
	if n == nil {
		return telefonVorschlaege{}, es, false
	}
	var ks []buchKarte
	if store, err := kontakteLaden(innen); err == nil {
		for _, c := range store.Sortiert() {
			if c.GeloeschtAm == nil { // the phone's book as it is now
				ks = append(ks, kartenLesen("privat/", c.Daten)...)
			}
		}
	}
	innen.jsonLesen(fachTelefonbuch, &es)
	s := n.telefonbuchSicht()
	s.modell, s.ereignisse = gruppennamenLaden(innen, s.gruppen), ereignisseLaden(innen)
	return telefonbuchVorschlaege(ks, s).ohne(es), es, true
}

// telefonbuchZeile is the line under Fragen: „5 Vorschläge fürs Telefonbuch ›“.
func (w *Web) telefonbuchZeile(b *strings.Builder) {
	if t, _, ok := w.telefonbuchStand(w.P.Telefonbuch); ok && t.Zahl() > 0 {
		fmt.Fprintf(b, `<p class=weiter-in><a href="%s">%s fürs Telefonbuch ›</a></p>`, telefonbuchTabPfad, esc(anzahl(t.Zahl(), "Vorschlag", "Vorschläge")))
	}
}

// telefonbuchTab is the tab (owner 2026-11-29, after using it: „suchen
// nach Personen oder Gruppennamen … Mitglieder nur in den Details …
// schnell an/abwählen“): one search over group and member names, the
// three sections in one form whose ticks cost nothing (telSkript counts
// them in the browser) and one bar that sends them at once; groups by
// their last message, those quiet for telAltMonate folded at the end;
// what she decided folded, the toast.
func (w *Web) telefonbuchTab(b *strings.Builder, r *http.Request) {
	innen := w.P.Telefonbuch
	t, es, ok := w.telefonbuchStand(innen)
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	switch {
	case !telefonbuchFrei(innen):
		fmt.Fprintf(b, `<p class=ruhig><span class="punkt grau"></span>%s</p>`, esc(saysTelefonbuchFrei))
		return
	case !ok:
		fmt.Fprintf(b, `<p class=ruhig><span class="punkt grau"></span>%s</p>`, esc(saysTelefonbuchNetz))
		return
	case t.Zahl()+len(t.Gruppen) == 0:
		fmt.Fprintf(b, `<div class=gut><span class=punkt></span><p>%s</p></div>`, esc(saysTelefonbuchLeer))
	default:
		fmt.Fprintf(b, `<p class=k>%s</p><form method=get action="/tresor" role=search id=tb-suche><input type=hidden name=tab value=telefonbuch><input type=search name=q id=tb-q value="%s" aria-label="Gruppe oder Person suchen" placeholder="Gruppe oder Person suchen …" autocomplete=off><button>Suchen</button></form>`,
			esc(saysTelefonbuchWozu), esc(q))
		fmt.Fprintf(b, `<form method=post action="%s" id=tb-wahl><input type=hidden name=q value="%s">`, telefonbuchPfad, esc(q))
		treffer := telGruppenAbschnitt(b, t.Gruppen, es, q, w.jetzt().AddDate(0, -telAltMonate, 0))
		treffer += telUeberAbschnitt(b, t.Ueber, es, q)
		treffer += telZusatzAbschnitt(b, t.Zusatz, es, q)
		fmt.Fprintf(b, `<p class=ruhig id=tb-nichts%s>%s</p>`, map[bool]string{true: " hidden"}[treffer > 0], esc(saysTelefonbuchNichtGefunden))
		b.WriteString(`<div class=tb-leiste><span class=tb-zahl aria-live=polite>Hak an, was auf dein Telefon soll.</span><span class=knoepfe>` + telNeinKn + telNehmen + `</span></div></form>`)
	}
	telErledigt(b, es)
	b.WriteString(telToast(es, r.URL.Query().Get("getan"), r.URL.Query().Get("m")))
}

// telAltMonate: a group without a message for so long is folded under „Ältere Gruppen“.
const telAltMonate = 24

const (
	telNehmen = `<button name=tu value=nehmen data-laeuft="Überträgt …">Übernehmen</button>`
	telNeinKn = `<button name=tu value=nein class=leise data-laeuft="Merkt es …">Nein</button>`
)

// telSuch is what the search compares a row by: its texts, klar.
func telSuch(teile ...string) string {
	for i, t := range teile {
		teile[i] = klar(t)
	}
	return strings.Join(teile, " ")
}

// telTrifft: every word of q is in such (q without a word: all are).
func telTrifft(q, such string) bool {
	for _, w := range strings.Fields(q) {
		if !strings.Contains(such, klar(w)) {
			return false
		}
	}
	return true
}

// telVerborgen is a row's hidden attribute when the search does not show it.
func telVerborgen(zeigen bool) string { return map[bool]string{false: " hidden"}[zeigen] }

// telStand is a row's note of a try Homes did not take.
func telStand(es map[string]telEntscheid, v telVorschlag) string {
	if e, da := es[v.id()]; da && e.Was == telVersucht {
		return `<span class="k fehler tb-stand">` + esc(cmp.Or(telStandText[e.Stand], "nicht übertragen")) + `</span>`
	}
	return ""
}

// telZuletzt is „zuletzt aktiv: März 2024“; "" for a group without a known message.
func telZuletzt(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return " · zuletzt aktiv: " + monate[t.Month()-1] + " " + fmt.Sprint(t.Year())
}

// telGruppenAbschnitt are the groups, the last active first, those
// before alt folded (open when the search finds one there); answers how
// many the search shows.
func telGruppenAbschnitt(b *strings.Builder, gs []telGruppenVorschlag, es map[string]telEntscheid, q string, alt time.Time) (treffer int) {
	if len(gs) == 0 {
		return 0
	}
	fmt.Fprintf(b, `<details class=karte id=tb-gruppen open><summary>Gruppen (%d)</summary><p class="knoepfe nur-skript"><button type=button class=leise data-alle=1>Alle Gruppen auswählen</button><button type=button class=leise data-alle=0>Keine</button></p><ul>`, len(gs))
	neu := slices.IndexFunc(gs, func(g telGruppenVorschlag) bool { return !g.Zuletzt.After(alt) })
	if neu < 0 {
		neu = len(gs)
	}
	for i, g := range gs {
		if i == neu {
			offen := q != "" && slices.ContainsFunc(gs[neu:], func(g telGruppenVorschlag) bool { z, _ := telGruppeTreffer(g, q); return z })
			fmt.Fprintf(b, `</ul><details id=tb-alt%s><summary>Ältere Gruppen (%d)</summary><ul>`, map[bool]string{true: " open"}[offen], len(gs)-neu)
		}
		if telGruppeZeile(b, g, es, q) {
			treffer++
		}
	}
	if neu < len(gs) {
		b.WriteString(`</ul></details>`)
	}
	b.WriteString(`</ul></details>`)
	return treffer
}

// telGruppeTreffer: the search shows g, by its name or title, or by the
// members it names (mit).
func telGruppeTreffer(g telGruppenVorschlag, q string) (zeigen bool, mit []string) {
	if telTrifft(q, telSuch(g.Name, g.Titel)) {
		return true, nil
	}
	for _, m := range g.Erkannt {
		if telTrifft(q, klar(m)) {
			mit = append(mit, m)
		}
	}
	return len(mit) > 0, mit
}

// telGruppeZeile is one group: its tick (none to take: off), name, how
// many of hers or its Info, its last message; its members, each to take
// ticked, only in its details. A search for a
// person shows the group with her named („mit Lena Berg“); false when the
// search hides it.
func telGruppeZeile(b *strings.Builder, g telGruppenVorschlag, es map[string]telEntscheid, q string) bool {
	quelle := map[string]string{quelleEigen: "dein Name für die Gruppe", quelleModell: "Vorschlag des Modells deiner Box", quelleRegel: "aus dem Gruppennamen"}[g.Quelle]
	zeigen, mit := telGruppeTreffer(g, q)
	mitText := ""
	for i, m := range mit {
		mitText += map[bool]string{true: "mit ", false: ", "}[i == 0] + `<mark>` + esc(m) + `</mark>`
	}
	fmt.Fprintf(b, `<li class=tb-reihe data-reihe data-such="%s"%s><input type=checkbox name=gruppe value="%s" aria-label="%s"%s><details><summary><b>%s</b><span class=k>%s%s</span><span class="k tb-mit"%s>%s</span></summary><p class=k>„%s“ · %s</p><div class=chips>`,
		esc(telSuch(g.Name, g.Titel)), telVerborgen(zeigen), esc(klar(g.Name)), esc(g.Name+" auswählen"), map[bool]string{true: " disabled"}[len(g.Mitglieder) == 0], esc(g.Name),
		esc(cmp.Or(g.Info, anzahl(len(g.Mitglieder), "deiner Kontakte", "deiner Kontakte"))), esc(telZuletzt(g.Zuletzt)),
		telVerborgen(len(mit) > 0), mitText, esc(g.Titel), esc(quelle))
	for _, m := range g.Mitglieder {
		klasse := map[bool]string{true: "chip treffer", false: "chip"}[slices.Contains(mit, m.Zeile.Name)]
		fmt.Fprintf(b, `<label class="%s" data-wer="%s"><input type=checkbox name=id value="%s" checked>%s%s</label>`, klasse, esc(m.Zeile.Name), esc(m.id()), esc(m.Zeile.Name), telStand(es, m))
	}
	for _, n := range g.Erkannt { // in it already
		if !slices.ContainsFunc(g.Mitglieder, func(m telVorschlag) bool { return m.Zeile.Name == n }) {
			fmt.Fprintf(b, `<span class="%s" data-wer="%s">%s</span>`, map[bool]string{true: "chip treffer", false: "chip"}[slices.Contains(mit, n)], esc(n), esc(n))
		}
	}
	b.WriteString(`</div></details></li>`)
	return zeigen
}

// telHaken is a line's tick with its text.
func telHaken(b *strings.Builder, v telVorschlag, es map[string]telEntscheid, text string) {
	fmt.Fprintf(b, `<label class=tb-haken><input type=checkbox name=id value="%s"><span>%s<span class=k>%s</span>%s</span></label>`, esc(v.id()), esc(text), esc(v.Weil), telStand(es, v))
}

func telUeberAbschnitt(b *strings.Builder, us []telVorschlag, es map[string]telEntscheid, q string) (treffer int) {
	if len(us) == 0 {
		return 0
	}
	fmt.Fprintf(b, `<details class=karte id=tb-ueber open><summary>Kennengelernt über (%d)</summary><ul>`, len(us))
	for _, u := range us {
		such := telSuch(u.Zeile.Name, u.Zeile.Nachher)
		if telTrifft(q, such) {
			treffer++
		}
		fmt.Fprintf(b, `<li class=tb-reihe data-reihe data-such="%s"%s>`, esc(such), telVerborgen(telTrifft(q, such)))
		telHaken(b, u, es, u.Zeile.Name+" – kennengelernt über "+u.Zeile.Nachher+"?")
		b.WriteString(`</li>`)
	}
	b.WriteString(`</ul></details>`)
	return treffer
}

var zahlWort = map[int]string{2: "Zwei", 3: "Drei", 4: "Vier", 5: "Fünf"}

func telZusatzAbschnitt(b *strings.Builder, vs []telVettern, es map[string]telEntscheid, q string) (treffer int) {
	if len(vs) == 0 {
		return 0
	}
	fmt.Fprintf(b, `<details class=karte id=tb-zusatz open><summary>Zusatz (%d)</summary><ul>`, len(vs))
	for _, v := range vs {
		teile := []string{v.Vorname}
		for _, z := range v.Zeilen {
			teile = append(teile, z.Zeile.Name, z.Zeile.Nachher)
		}
		such := telSuch(teile...)
		if telTrifft(q, such) {
			treffer++
		}
		wie := cmp.Or(zahlWort[len(v.Zeilen)], fmt.Sprint(len(v.Zeilen)))
		fmt.Fprintf(b, `<li data-such="%s"%s><p class=tb-kopf><b>%s</b></p>`, esc(such), telVerborgen(telTrifft(q, such)), esc(wie+" "+v.Vorname+":"))
		for _, z := range v.Zeilen {
			b.WriteString(`<div class=tb-reihe data-reihe>`)
			telHaken(b, z, es, z.Zeile.Name)
			fmt.Fprintf(b, `<input name="z.%s" value="%s" maxlength=%d aria-label="Zusatz für %s"></div>`, esc(z.id()), esc(z.Zeile.Nachher), zusatzMax, esc(z.Zeile.Name))
		}
		b.WriteString(`</li>`)
	}
	b.WriteString(`</ul></details>`)
	return treffer
}

// telFormKopf opens a form of what she decided (Rückgängig, Vergessen).
func telFormKopf(b *strings.Builder) {
	fmt.Fprintf(b, `<form method=post action="%s" class="sofort knoepfe">`, telefonbuchPfad)
}

// telSatz is a decided line as one sentence: „Lena Berg: Gruppe „Kita““.
func telSatz(z telefonZeile) string {
	switch z.Art {
	case telGruppe:
		return z.Name + ": Gruppe „" + z.Nachher + "“"
	case telUeber:
		return z.Name + ": kennengelernt über " + z.Nachher
	}
	return z.Name + ": Zusatz „" + z.Nachher + "“"
}

// telErledigt is what she took and refused, folded, each to take back or forget.
func telErledigt(b *strings.Builder, es map[string]telEntscheid) {
	var ids []string
	for id, e := range es {
		if e.Was != telVersucht {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return
	}
	slices.SortFunc(ids, func(x, y string) int { return es[y].Am.Compare(es[x].Am) })
	fmt.Fprintf(b, `<details class=karte id=tb-erledigt><summary>Übernommen und abgelehnt (%d)</summary><ul>`, len(ids))
	for _, id := range ids {
		e := es[id]
		was := "übernommen"
		if e.Was == telNein {
			was = "abgelehnt"
		}
		fmt.Fprintf(b, `<li class=tu><div>%s<span class=k>%s</span></div>`, esc(telSatz(e.Zeile)), esc(was))
		telFormKopf(b)
		fmt.Fprintf(b, `<input type=hidden name=id value="%s">`, esc(id))
		if e.Was == telGenommen {
			b.WriteString(`<button name=tu value=zurueck class=leise data-laeuft="Nimmt zurück …">Rückgängig</button>`)
		}
		b.WriteString(`<button name=tu value=vergessen class=leise data-laeuft="Vergisst …">Vergessen</button></form></li>`)
	}
	b.WriteString(`</ul></details>`)
}

// telMeldung says how the tap getan ended (m: a sentence of
// telefonbuchMeldungen), the ids it took or refused, and whether any.
func telMeldung(es map[string]telEntscheid, getan, m string) (string, []string, bool) {
	var teile, ids []string
	zahl, nein, gruppen := 0, 0, map[string]bool{}
	stand := map[string]int{}
	for id, e := range es {
		if getan == "" || e.Tap != getan {
			continue
		}
		switch {
		case e.Was == telGenommen && e.Zurueck != "":
			stand["zurück: "+telStandText[e.Zurueck]]++
		case e.Was == telGenommen:
			zahl++
			ids = append(ids, id)
			gruppen[map[bool]string{true: e.Zeile.Nachher}[e.Zeile.Art == telGruppe]] = true
		case e.Was == telNein:
			nein++
			ids = append(ids, id)
		default:
			stand[telStandText[e.Stand]]++
		}
	}
	if s := telefonbuchMeldungen[m]; s != "" {
		teile = append(teile, s)
	}
	if zahl > 0 {
		satz := anzahl(zahl, "übernommen", "übernommen")
		if len(gruppen) == 1 {
			for g := range gruppen {
				if g != "" {
					satz = anzahl(zahl, "Kontakt", "Kontakte") + ": Gruppe „" + g + "“"
				}
			}
		}
		teile = append(teile, satz+" · dein Telefon trägt es ein")
	}
	if nein > 0 {
		teile = append(teile, anzahl(nein, "abgelehnt", "abgelehnt")+" · gemerkt, kommt nicht wieder")
	}
	for _, s := range slices.Sorted(maps.Keys(stand)) {
		teile = append(teile, fmt.Sprintf("%d %s", stand[s], s))
	}
	return strings.Join(teile, " · "), ids, zahl > 0
}

// telToast is the page's toast of the tap getan, with Rückgängig.
func telToast(es map[string]telEntscheid, getan, m string) string {
	satz, ids, genommen := telMeldung(es, getan, m)
	if satz == "" {
		return ""
	}
	zeichen, rolle := "✓ ", "status"
	if len(ids) == 0 {
		zeichen, rolle = "", "alert"
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<div class=toast role=%s><span>%s%s</span>`, rolle, zeichen, esc(satz))
	if len(ids) > 0 {
		telFormKopf(&b)
		for _, id := range ids {
			fmt.Fprintf(&b, `<input type=hidden name=id value="%s">`, esc(id))
		}
		tu := map[bool]string{true: "zurueck", false: "vergessen"}[genommen]
		fmt.Fprintf(&b, `<button name=tu value=%s class=leise data-laeuft="Nimmt zurück …">Rückgängig</button></form>`, tu)
	}
	return b.String() + `</div>`
}

// telefonbuchPost is the bar's Übernehmen or Nein (the ticked groups'
// ticked members, the ticked Über and Zusätze: all in one go), or a row's
// Rückgängig or Vergessen. Closed or not granted: nothing is read or
// sent. The tab's script asks for JSON (telAntwort) and marks the rows in
// place; without it the browser follows to the tab and its toast.
func (w *Web) telefonbuchPost(rw http.ResponseWriter, r *http.Request) {
	innen := w.P.Telefonbuch
	if w.Tresor.Stand().Zustand != Offen {
		w.telAbbruch(rw, r, http.StatusLocked, saysTelefonbuchZu)
		return
	}
	t, es, ok := w.telefonbuchStand(innen)
	if !ok || !innen.darf(tresor.Beziehungen, tresor.Schreiben) { // what she decides must be kept, or it would come back
		w.telAbbruch(rw, r, http.StatusForbidden, saysTelefonbuchFrei)
		return
	}
	r.ParseForm()
	tap, m := zufallHex(), ""
	offen := map[string]telVorschlag{}
	for _, v := range t.alle() {
		offen[v.id()] = v
	}
	gewaehlt := r.PostForm["id"]
	switch tu := r.PostFormValue("tu"); tu {
	case "vergessen":
		for _, id := range gewaehlt {
			delete(es, id)
		}
	case "zurueck":
		m = w.telZurueck(r.Context(), innen, es, gewaehlt, tap)
	case "nehmen", "nein":
		ids, ohne := telAuswahl(t, r.PostForm["gruppe"], gewaehlt)
		switch {
		case len(ids) == 0:
			m = "nichts"
		case tu == "nein":
			telMerken(es, offen, ids, telNein, tap, w.jetzt())
		default:
			telMerken(es, offen, ohne, telNein, tap, w.jetzt()) // the members she untied in a group she took are a no
			m = w.telNehmen(r.Context(), innen, es, offen, ids, r.PostForm, tap)
		}
		gewaehlt = append(ids, ohne...)
	}
	if err := innen.jsonSchreiben(fachTelefonbuch, es); err != nil && !innen.auf() {
		w.telAbbruch(rw, r, http.StatusLocked, saysTelefonbuchHalb)
		return
	} else if err != nil {
		log.Printf("archiv: Fürs Telefonbuch: nicht gespeichert: %v", err)
		w.telAbbruch(rw, r, http.StatusInternalServerError, saysUmfeldSpeichern)
		return
	}
	if w.Geaendert != nil {
		w.Geaendert() // the count for Homes
	}
	if telWillJSON(r) {
		telAntworten(rw, http.StatusOK, telAntwortVon(es, gewaehlt, tap, m))
		return
	}
	http.Redirect(rw, r, telefonbuchTabPfad+"&"+url.Values{"getan": {tap}, "m": {m}, "q": {r.PostFormValue("q")}}.Encode(), http.StatusSeeOther)
}

// telAuswahl are the lines she ticked: the ticked members of each ticked
// group (gruppen, klar), the ticked Über and Zusätze; ohne the members of
// a ticked group she untied.
func telAuswahl(t telefonVorschlaege, gruppen, ids []string) (gewaehlt, ohne []string) {
	an, inGruppe := map[string]bool{}, map[string]bool{}
	for _, id := range ids {
		an[id] = true
	}
	for _, g := range t.Gruppen {
		dabei := slices.Contains(gruppen, klar(g.Name))
		for _, v := range g.Mitglieder {
			inGruppe[v.id()] = true
			switch {
			case dabei && an[v.id()]:
				gewaehlt = append(gewaehlt, v.id())
			case dabei:
				ohne = append(ohne, v.id())
			}
		}
	}
	for _, id := range ids {
		if !inGruppe[id] && !slices.Contains(gewaehlt, id) {
			gewaehlt = append(gewaehlt, id)
		}
	}
	return gewaehlt, ohne
}

// telAntwort is the tap's end for the tab's script: the bar's sentence
// and each line's state — genommen, nein, versucht (Text says why) or
// offen (a suggestion again).
type telAntwort struct {
	Meldung string                    `json:"meldung"`
	Fehler  bool                      `json:"fehler,omitempty"`
	Zeilen  map[string]telZeilenStand `json:"zeilen,omitempty"`
}

type telZeilenStand struct {
	Was  string `json:"was"`
	Text string `json:"text,omitempty"`
}

// telAntwortVon is how the tap ended for the lines ids.
func telAntwortVon(es map[string]telEntscheid, ids []string, tap, m string) telAntwort {
	satz, _, _ := telMeldung(es, tap, m)
	a := telAntwort{Meldung: satz, Zeilen: map[string]telZeilenStand{}, Fehler: m != "" && m != "zurueck"}
	for _, id := range ids {
		e, da := es[id]
		switch {
		case !da:
			a.Zeilen[id] = telZeilenStand{Was: "offen"}
		case e.Tap != tap:
		case e.Was == telVersucht:
			a.Zeilen[id], a.Fehler = telZeilenStand{Was: e.Was, Text: cmp.Or(telStandText[e.Stand], "nicht übertragen")}, true
		case e.Zurueck != "":
			a.Zeilen[id], a.Fehler = telZeilenStand{Was: e.Was, Text: "nicht zurückgenommen: " + telStandText[e.Zurueck]}, true
		default:
			a.Zeilen[id] = telZeilenStand{Was: e.Was, Text: map[string]string{telGenommen: "übernommen", telNein: "abgelehnt"}[e.Was]}
		}
	}
	return a
}

// telWillJSON: the tab's script sent the tap and reads the answer itself.
func telWillJSON(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), "application/json")
}

func telAntworten(rw http.ResponseWriter, code int, a telAntwort) {
	rw.Header().Set("Content-Type", "application/json; charset=utf-8")
	rw.WriteHeader(code)
	json.NewEncoder(rw).Encode(a)
}

// telAbbruch says why nothing (more) was done: to the script as JSON, else as the page.
func (w *Web) telAbbruch(rw http.ResponseWriter, r *http.Request, code int, satz string) {
	if telWillJSON(r) {
		telAntworten(rw, code, telAntwort{Meldung: satz, Fehler: true})
		return
	}
	w.antwort(rw, r, code, "", satz)
}

// telMerken keeps the open suggestions ids as was.
func telMerken(es map[string]telEntscheid, offen map[string]telVorschlag, ids []string, was, tap string, am time.Time) {
	for _, id := range ids {
		if v, da := offen[id]; da {
			es[id] = telEntscheid{Was: was, Zeile: v.Zeile, Tap: tap, Am: am}
		}
	}
}

// telNehmen sends the open suggestions ids (a Zusatz as she edited it,
// z.<id>) and keeps how each ended; the answer is a telefonbuchMeldungen key.
func (w *Web) telNehmen(ctx context.Context, innen Innen, es map[string]telEntscheid, offen map[string]telVorschlag, ids []string, form url.Values, tap string) string {
	var zs []telefonZeile
	var zu []string
	for _, id := range ids {
		v, da := offen[id]
		if !da || slices.Contains(zu, id) {
			continue
		}
		if z, bearbeitet := form["z."+id]; bearbeitet && v.Zeile.Art == telZusatz {
			v.Zeile.Nachher = strings.Join(strings.Fields(z[0]), " ")
			if !eineZeile(v.Zeile.Nachher) || len([]rune(v.Zeile.Nachher)) > zusatzMax {
				continue
			}
		}
		zs, zu = append(zs, v.Zeile), append(zu, id)
	}
	if len(zs) == 0 {
		return "vorbei"
	}
	stands, err := w.telefonbuchSenden(ctx, innen, zs)
	for i, s := range stands {
		e := telEntscheid{Was: telVersucht, Zeile: zs[i], Stand: s, Tap: tap, Am: w.jetzt()}
		if s == "angenommen" || s == "schon" {
			e.Was = telGenommen
		}
		es[zu[i]] = e
	}
	return telFehler(err)
}

// telZurueck sends the reverse of each taken ids Homes accepted (one the
// phone had already, schon, is only forgotten: the reverse would take
// away what was there before); a reverse Homes takes forgets it.
func (w *Web) telZurueck(ctx context.Context, innen Innen, es map[string]telEntscheid, ids []string, tap string) string {
	var zs []telefonZeile
	var zu []string
	for _, id := range ids {
		e, da := es[id]
		switch {
		case !da || e.Was == telVersucht || slices.Contains(zu, id):
		case e.Was == telNein || e.Stand == "schon":
			delete(es, id)
		default:
			z := e.Zeile
			z.Vorher, z.Nachher = e.Zeile.Nachher, e.Zeile.Vorher
			zs, zu = append(zs, z), append(zu, id)
		}
	}
	if len(zs) == 0 {
		return "zurueck"
	}
	stands, err := w.telefonbuchSenden(ctx, innen, zs)
	for i, s := range stands {
		if s == "angenommen" || s == "schon" {
			delete(es, zu[i])
			continue
		}
		e := es[zu[i]]
		e.Zurueck, e.Tap = s, tap
		es[zu[i]] = e
	}
	if err == nil && len(stands) > 0 {
		return "zurueck"
	}
	return telFehler(err)
}

// telFehler is the sentence's key for a failed send; "" none.
func telFehler(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, errKeinHomes):
		return "homes"
	case errors.Is(err, errTresorZu):
		return "" // the vault is closed: the tap's page says it
	case errors.Is(err, context.DeadlineExceeded):
		return "zeit"
	}
	log.Printf("archiv: Fürs Telefonbuch: Homes: %v", err)
	return "weg"
}

var errTresorZu = errors.New("der Tresor wurde abgeschlossen")

type telefonPaket struct {
	Person string         `json:"person"`
	Am     time.Time      `json:"am"`
	Nonce  string         `json:"nonce"`
	Zeilen []telefonZeile `json:"zeilen"`
}

// telefonbuchSenden posts zs to Homes in packets of telefonbuchPaket and
// answers each line's stand, as far as it went; a vault closed between
// two packets stops after the one sent.
func (w *Web) telefonbuchSenden(ctx context.Context, innen Innen, zs []telefonZeile) ([]string, error) {
	var out []string
	for i := 0; i < len(zs); i += telefonbuchPaket {
		if !innen.auf() {
			return out, errTresorZu
		}
		teil := zs[i:min(len(zs), i+telefonbuchPaket)]
		p := telefonPaket{Person: w.Person, Am: w.jetzt().UTC(), Nonce: zufallHex() + zufallHex(), Zeilen: teil}
		d, s := homesSignieren(w.HomesSecret, telefonbuchVersion, p)
		body, err := w.homesPosten(ctx, telefonbuchHomesPfad, d, s)
		if err != nil {
			return out, err
		}
		var a struct {
			OK     bool `json:"ok"`
			Zeilen []struct {
				UID, Art, Stand string
			} `json:"zeilen"`
		}
		if json.Unmarshal(body, &a) != nil || !a.OK || len(a.Zeilen) != len(teil) {
			return out, fmt.Errorf("Homes antwortet außerhalb des Vertrags (%d Zeilen)", len(a.Zeilen))
		}
		for j, z := range a.Zeilen {
			if z.UID != teil[j].UID || z.Art != teil[j].Art {
				z.Stand = "fehler"
			}
			out = append(out, z.Stand)
		}
	}
	return out, nil
}

// zufallHex is 16 random hex digits.
func zufallHex() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// telSkript is the tab's (owner 2026-11-29: „schnell an/abwählen“): a
// tick only counts, in the browser („12 ausgewählt“); a group's tick
// takes its members (ticked in its details), a member ticked ticks its
// group; typing a Zusatz ticks it. The search filters the rows as she
// types, by group and member name (klar, as telTrifft), names the
// members it found („mit Lena Berg“) and opens „Ältere Gruppen“ when it
// finds one there; „Alle Gruppen auswählen“ and „Keine“ take the groups
// she sees. Übernehmen and Nein send every tick in one request and mark
// each row with its end, a row's Rückgängig sends its lines back; no
// answer in 30 s is said on the bar. Without script the search is a GET
// (?q=) and the bar a plain form.
const telSkript = `<script>
document.documentElement.classList.add('js');
(function(){
function klar(s){s=s.toLowerCase().replace(/ä/g,'ae').replace(/ö/g,'oe').replace(/ü/g,'ue').replace(/ß/g,'ss').replace(/&/g,'und');try{s=s.normalize('NFD').replace(/[\u0300-\u036f]/g,'')}catch(e){}return s.replace(/[^\p{L}\p{N}]/gu,'')}
function form(){return document.getElementById('tb-wahl')}
function alle(el,sel){return [].slice.call(el.querySelectorAll(sel))}
function frei(r){return alle(r,'input[name=id]').filter(function(i){return !i.disabled})}
function gruppeVon(i){var r=i.closest('[data-reihe]');return r&&r.querySelector('input[name=gruppe]')}
function stimmt(g){var ms=frei(g.closest('[data-reihe]')),an=ms.filter(function(i){return i.checked}).length;g.disabled=!ms.length;if(!ms.length)g.checked=false;g.indeterminate=g.checked&&an>0&&an<ms.length}
function zaehlen(satz,fehler){var f=form();if(!f)return;var n=alle(f,'input[name=id]').filter(function(i){var g=gruppeVon(i);return i.checked&&!i.disabled&&(!g||g.checked)}).length,z=f.querySelector('.tb-zahl');
z.textContent=satz||(n?n+' ausgewählt':'Hak an, was auf dein Telefon soll.');z.classList.toggle('fehler',!!fehler);alle(f,'.tb-leiste button').forEach(function(b){b.disabled=!n||!!f.dataset.laeuft})}
function reihe(r){var ls=alle(r,'input[name=id]'),ids=ls.filter(function(i){return i.dataset.was}).map(function(i){return i.value}),g=r.querySelector('input[name=gruppe]'),b=r.querySelector('.tb-zurueck'),e=r.querySelector('.tb-ergebnis');
if(g){stimmt(g);var n={genommen:0,nein:0,versucht:0};ls.forEach(function(i){var w=i.dataset.was||(i.closest('label').querySelector('.tb-stand.fehler')?'versucht':'');if(w)n[w]++});
var t=[n.genommen&&n.genommen+' übernommen',n.nein&&n.nein+' abgelehnt',n.versucht&&n.versucht+' nicht übertragen'].filter(Boolean).join(' · ');
if(!e){e=document.createElement('span');e.className='k tb-ergebnis';r.insertBefore(e,b)}e.textContent=t;e.classList.toggle('fehler',n.versucht>0)}
if(ids.length&&!b){b=document.createElement('button');b.type='button';b.className='leise tb-zurueck';b.textContent='Rückgängig';r.appendChild(b)}
if(b){if(ids.length)b.dataset.ids=ids.join('\n');else b.remove()}r.classList.toggle('fertig',ls.every(function(i){return i.disabled}))}
function zeigen(f,a){var by={},rs=[];alle(f,'input[name=id]').forEach(function(i){by[i.value]=i});
Object.keys(a.zeilen||{}).forEach(function(id){var i=by[id],z=a.zeilen[id];if(!i)return;var l=i.closest('label'),s=l.querySelector('.tb-stand'),fertig=z.was==='genommen'||z.was==='nein';
if(!s){s=document.createElement('span');s.className='k tb-stand';l.appendChild(s)}s.textContent=z.text||'';s.classList.toggle('fehler',z.was==='versucht'||(fertig&&(z.text||'').indexOf('nicht')===0));
i.disabled=fertig;i.dataset.was=fertig?z.was:'';l.classList.toggle('fertig',fertig);if(fertig||z.was==='offen')i.checked=z.was==='offen'&&!!gruppeVon(i);if(rs.indexOf(i.closest('[data-reihe]'))<0)rs.push(i.closest('[data-reihe]'))});
rs.forEach(reihe);zaehlen(a.meldung,a.fehler)}
function senden(body,b){var f=form(),alt=b.textContent,c=window.AbortController&&new AbortController(),uhr=setTimeout(function(){if(c)c.abort()},30000);
f.dataset.laeuft=1;alle(f,'.tb-leiste button,.tb-zurueck').forEach(function(x){x.disabled=true});b.textContent=b.dataset.laeuft||'Nimmt zurück …';b.setAttribute('aria-busy','true');
fetch(f.action,{method:'POST',body:body,credentials:'same-origin',headers:{'Accept':'application/json'},signal:c&&c.signal}).then(function(r){return r.json()}).then(function(a){delete f.dataset.laeuft;zeigen(f,a)},function(){delete f.dataset.laeuft;zaehlen('Keine Antwort von deinem Archiv. Lade die Seite neu, dann siehst du, was übernommen ist.',true)}).then(function(){clearTimeout(uhr);if(b.isConnected){b.textContent=alt;b.removeAttribute('aria-busy')}alle(f,'.tb-zurueck').forEach(function(x){x.disabled=false})})}
function suchen(q){var ws=q.split(/\s+/).map(klar).filter(Boolean),zu=0,f=form();if(!f)return;
alle(f,'[data-such]').forEach(function(el){var s=el.dataset.such,passt=ws.every(function(w){return s.indexOf(w)>=0}),mit=[];
alle(el,'[data-wer]').forEach(function(m){var k=klar(m.dataset.wer),ja=!passt&&ws.every(function(w){return k.indexOf(w)>=0});if(ja)mit.push(m.dataset.wer);m.classList.toggle('treffer',ja)});
el.hidden=!passt&&!mit.length;if(!el.hidden)zu++;var t=el.querySelector('.tb-mit');
if(t){t.textContent='';mit.forEach(function(n,j){t.appendChild(document.createTextNode(j?', ':'mit '));var k=document.createElement('mark');k.textContent=n;t.appendChild(k)});t.hidden=!mit.length}});
var alt=document.getElementById('tb-alt');if(alt&&ws.length&&alle(alt,'[data-such]').some(function(el){return !el.hidden}))alt.open=true;var n=document.getElementById('tb-nichts');if(n)n.hidden=zu>0}
document.addEventListener('DOMContentLoaded',function(){var f=form();if(!f)return;alle(f,'input[name=gruppe]').forEach(stimmt);zaehlen()});
document.addEventListener('change',function(e){var i=e.target,f=form();if(!f||!f.contains(i)||i.type!=='checkbox')return;var g=i.name==='gruppe'?i:gruppeVon(i);
if(g&&i===g&&g.checked&&!frei(g.closest('[data-reihe]')).some(function(m){return m.checked}))frei(g.closest('[data-reihe]')).forEach(function(m){m.checked=true});
if(g&&i!==g)g.checked=frei(g.closest('[data-reihe]')).some(function(m){return m.checked});if(g)stimmt(g);zaehlen()});
document.addEventListener('input',function(e){var i=e.target;if(i.id==='tb-q')suchen(i.value);else if(i.name&&i.name.indexOf('z.')===0&&form()&&form().contains(i)){var h=i.closest('[data-reihe]').querySelector('input[name=id]');if(!h.disabled)h.checked=true;zaehlen()}});
document.addEventListener('submit',function(e){var f=e.target,s=e.submitter;if(f.id==='tb-suche'&&window.fetch){e.preventDefault();suchen(document.getElementById('tb-q').value);return}
if(f.id!=='tb-wahl'||f.dataset.ohne||!window.fetch||!window.URLSearchParams)return;e.preventDefault();if(f.dataset.laeuft)return;var d=new URLSearchParams(new FormData(f));if(s&&s.name)d.append(s.name,s.value);senden(d,s||f.querySelector('.tb-leiste button'))});
document.addEventListener('click',function(e){var b=e.target.closest&&e.target.closest('[data-alle],.tb-zurueck'),f=form();if(!b||!f||!f.contains(b))return;
if(b.classList.contains('tb-zurueck')){var d=new URLSearchParams();d.append('tu','zurueck');b.dataset.ids.split('\n').forEach(function(i){d.append('id',i)});senden(d,b);return}
alle(f,'input[name=gruppe]').forEach(function(g){if(g.disabled||g.closest('[hidden],details:not([open])'))return;g.checked=b.dataset.alle==='1';var ms=frei(g.closest('[data-reihe]'));if(g.checked&&!ms.some(function(m){return m.checked}))ms.forEach(function(m){m.checked=true});stimmt(g)});zaehlen()});
})();
</script>`

// telCSS is the tab's look: a row with its tick, the bar at the bottom.
const telCSS = `.js .nur-skript{display:flex}.nur-skript{display:none}.tb-alle{padding:0 14px}
.tb-reihe{display:flex;flex-wrap:wrap;gap:4px 12px;align-items:flex-start;padding:6px 14px;border-top:1px solid var(--line)}.tb-reihe>details{flex:1;min-width:0}.tb-reihe>details>summary{min-height:44px;cursor:pointer;padding:4px 0}.tb-reihe summary b,.tb-reihe summary .k{display:block}
.tb-reihe>input[type=checkbox],.tb-haken>input{width:24px;height:24px;margin:10px 0;flex:none;accent-color:var(--accent)}.tb-haken{display:flex;gap:12px;align-items:flex-start;flex:1;min-height:44px}.tb-haken>span{padding:10px 0}.tb-haken .k{display:block}
.tb-kopf{margin:10px 14px 0}.tb-reihe>input[name^="z."]{margin-left:36px}.tb-stand{display:block}.fertig{opacity:.6}.tb-ergebnis{align-self:center}.tb-zurueck{align-self:center}
.chip.treffer{border-color:var(--accent)}mark{background:var(--accent-soft);color:inherit;border-radius:4px;padding:0 2px}#tb-alt>summary{padding:10px 14px;min-height:44px;cursor:pointer;color:var(--muted)}#tb-suche{display:flex;gap:8px;margin:0 0 12px}#tb-suche input{flex:1}
.tb-leiste{position:sticky;bottom:0;z-index:4;display:flex;align-items:center;justify-content:space-between;gap:10px;margin:12px 0 0;padding:10px 14px calc(10px + env(safe-area-inset-bottom));background:var(--panel);border:1px solid var(--edge);border-radius:14px}.tb-zahl.fehler{color:var(--danger)}`
