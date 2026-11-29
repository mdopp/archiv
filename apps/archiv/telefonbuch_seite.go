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
// Gruppen, Kennengelernt über, Zusatz — each a plain form (no script
// needed; the page's script sends it in the background). Only the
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
)

// telefonbuchPaket is how many lines go in one packet (homes uebernahme.TelefonbuchZeilen).
var telefonbuchPaket = 200

var telefonbuchMeldungen = map[string]string{"homes": saysTelefonbuchHomes, "weg": saysTelefonbuchWeg, "zeit": saysTelefonbuchZeit,
	"zurueck": saysTelefonbuchZurueck, "vorbei": saysTelefonbuchVorbei}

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

// ohne are t without what she took or refused; a section left empty goes.
func (t telefonVorschlaege) ohne(es map[string]telEntscheid) telefonVorschlaege {
	weg := func(v telVorschlag) bool { e, da := es[v.id()]; return da && e.Was != telVersucht }
	for i := range t.Gruppen {
		t.Gruppen[i].Mitglieder = slices.DeleteFunc(t.Gruppen[i].Mitglieder, weg)
	}
	t.Gruppen = slices.DeleteFunc(t.Gruppen, func(g telGruppenVorschlag) bool { return len(g.Mitglieder) == 0 })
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

// telefonbuchTab is the tab: the three sections, what she decided folded, the toast.
func (w *Web) telefonbuchTab(b *strings.Builder, r *http.Request) {
	innen := w.P.Telefonbuch
	t, es, ok := w.telefonbuchStand(innen)
	switch {
	case !telefonbuchFrei(innen):
		fmt.Fprintf(b, `<p class=ruhig><span class="punkt grau"></span>%s</p>`, esc(saysTelefonbuchFrei))
		return
	case !ok:
		fmt.Fprintf(b, `<p class=ruhig><span class="punkt grau"></span>%s</p>`, esc(saysTelefonbuchNetz))
		return
	case t.Zahl() == 0:
		fmt.Fprintf(b, `<div class=gut><span class=punkt></span><p>%s</p></div>`, esc(saysTelefonbuchLeer))
	default:
		fmt.Fprintf(b, `<p class=k>%s</p>`, esc(saysTelefonbuchWozu))
	}
	telGruppenAbschnitt(b, t.Gruppen, es)
	telUeberAbschnitt(b, t.Ueber, es)
	telZusatzAbschnitt(b, t.Zusatz, es)
	telErledigt(b, es)
	b.WriteString(telToast(es, r.URL.Query().Get("getan"), r.URL.Query().Get("m")))
}

// telFormKopf opens a form of the tab.
func telFormKopf(b *strings.Builder) {
	fmt.Fprintf(b, `<form method=post action="%s" class="sofort knoepfe">`, telefonbuchPfad)
}

const (
	telNehmen = `<button name=tu value=nehmen data-laeuft="Überträgt …">Übernehmen</button>`
	telNeinKn = `<button name=tu value=nein class=leise data-laeuft="Merkt es …">Nein</button>`
)

// telStand is a row's note of a try Homes did not take.
func telStand(es map[string]telEntscheid, v telVorschlag) string {
	if e, da := es[v.id()]; da && e.Was == telVersucht {
		return `<span class="k fehler">` + esc(cmp.Or(telStandText[e.Stand], "nicht übertragen")) + `</span>`
	}
	return ""
}

func telGruppenAbschnitt(b *strings.Builder, gs []telGruppenVorschlag, es map[string]telEntscheid) {
	if len(gs) == 0 {
		return
	}
	fmt.Fprintf(b, `<details class=karte id=tb-gruppen open><summary>Gruppen (%d)</summary>`, len(gs))
	if len(gs) > 1 {
		telFormKopf(b)
		fmt.Fprintf(b, `<button name=tu value=alle data-laeuft="Überträgt …">Alle Gruppen übernehmen (%d)</button></form>`, len(gs))
	}
	b.WriteString(`<ul>`)
	for _, g := range gs {
		quelle := map[string]string{quelleEigen: "dein Name für die Gruppe", quelleModell: "Vorschlag des Modells deiner Box", quelleRegel: "aus dem Gruppennamen"}[g.Quelle]
		fmt.Fprintf(b, `<li><p><b>%s</b> · %s</p><p class=k>„%s“ · %s</p>`, esc(g.Name), esc(anzahl(len(g.Mitglieder), "deiner Kontakte", "deiner Kontakte")), esc(g.Titel), esc(quelle))
		telFormKopf(b)
		fmt.Fprintf(b, `<input type=hidden name=gruppe value="%s"><div class=chips>`, esc(klar(g.Name)))
		for _, m := range g.Mitglieder {
			fmt.Fprintf(b, `<label class=chip><input type=checkbox name=id value="%s" checked>%s ✕</label>%s`, esc(m.id()), esc(m.Zeile.Name), telStand(es, m))
		}
		b.WriteString(`</div>` + telNehmen + telNeinKn + `</form></li>`)
	}
	b.WriteString(`</ul></details>`)
}

func telUeberAbschnitt(b *strings.Builder, us []telVorschlag, es map[string]telEntscheid) {
	if len(us) == 0 {
		return
	}
	fmt.Fprintf(b, `<details class=karte id=tb-ueber open><summary>Kennengelernt über (%d)</summary><ul>`, len(us))
	for _, u := range us {
		fmt.Fprintf(b, `<li class=tu><div>%s<span class=k>%s</span>%s</div>`, esc(u.Zeile.Name+" – kennengelernt über "+u.Zeile.Nachher+"?"), esc(u.Weil), telStand(es, u))
		telFormKopf(b)
		fmt.Fprintf(b, `<input type=hidden name=id value="%s">%s%s</form></li>`, esc(u.id()), telNehmen, telNeinKn)
	}
	b.WriteString(`</ul></details>`)
}

var zahlWort = map[int]string{2: "Zwei", 3: "Drei", 4: "Vier", 5: "Fünf"}

func telZusatzAbschnitt(b *strings.Builder, vs []telVettern, es map[string]telEntscheid) {
	if len(vs) == 0 {
		return
	}
	fmt.Fprintf(b, `<details class=karte id=tb-zusatz open><summary>Zusatz (%d)</summary><ul>`, len(vs))
	for _, v := range vs {
		wie := cmp.Or(zahlWort[len(v.Zeilen)], fmt.Sprint(len(v.Zeilen)))
		fmt.Fprintf(b, `<li><p><b>%s</b></p>`, esc(wie+" "+v.Vorname+":"))
		telFormKopf(b)
		for _, z := range v.Zeilen {
			fmt.Fprintf(b, `<input type=hidden name=id value="%s"><label class=tu><span>%s<span class=k>%s</span>%s</span><input name="z.%s" value="%s" maxlength=%d aria-label="Zusatz für %s"></label><button name=nein value="%s" class=leise data-laeuft="Merkt es …">Nein</button>`,
				esc(z.id()), esc(z.Zeile.Name), esc(z.Weil), telStand(es, z), esc(z.id()), esc(z.Zeile.Nachher), zusatzMax, esc(z.Zeile.Name), esc(z.id()))
		}
		b.WriteString(telNehmen + `</form></li>`)
	}
	b.WriteString(`</ul></details>`)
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

// telToast says how the tap getan ended (m: a sentence of telefonbuchMeldungen).
func telToast(es map[string]telEntscheid, getan, m string) string {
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
		teile = append(teile, "gemerkt, kommt nicht wieder")
	}
	for _, s := range slices.Sorted(maps.Keys(stand)) {
		teile = append(teile, fmt.Sprintf("%d %s", stand[s], s))
	}
	if len(teile) == 0 {
		return ""
	}
	zeichen, rolle := "✓ ", "status"
	if zahl+nein == 0 {
		zeichen, rolle = "", "alert"
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<div class=toast role=%s><span>%s%s</span>`, rolle, zeichen, esc(strings.Join(teile, " · ")))
	if len(ids) > 0 {
		telFormKopf(&b)
		for _, id := range ids {
			fmt.Fprintf(&b, `<input type=hidden name=id value="%s">`, esc(id))
		}
		tu := map[bool]string{true: "zurueck", false: "vergessen"}[zahl > 0]
		fmt.Fprintf(&b, `<button name=tu value=%s class=leise data-laeuft="Nimmt zurück …">Rückgängig</button></form>`, tu)
	}
	return b.String() + `</div>`
}

// telefonbuchPost is a tap of the tab: Übernehmen (one group's ticked
// members, an Über, a first name's Zusätze, „Alle Gruppen“), Nein,
// Rückgängig, Vergessen. Closed or not granted: nothing is read or sent.
func (w *Web) telefonbuchPost(rw http.ResponseWriter, r *http.Request) {
	innen := w.P.Telefonbuch
	if w.Tresor.Stand().Zustand != Offen {
		w.antwort(rw, r, http.StatusLocked, "", saysTelefonbuchZu)
		return
	}
	t, es, ok := w.telefonbuchStand(innen)
	if !ok || !innen.darf(tresor.Beziehungen, tresor.Schreiben) { // what she decides must be kept, or it would come back
		w.antwort(rw, r, http.StatusForbidden, "", saysTelefonbuchFrei)
		return
	}
	r.ParseForm()
	tap, m := zufallHex(), ""
	offen := map[string]telVorschlag{}
	for _, v := range t.alle() {
		offen[v.id()] = v
	}
	gewaehlt := r.PostForm["id"]
	switch tu := r.PostFormValue("tu"); {
	case r.PostFormValue("nein") != "":
		telMerken(es, offen, []string{r.PostFormValue("nein")}, telNein, tap, w.jetzt())
	case tu == "nein":
		telMerken(es, offen, telDerGruppe(t, r.PostFormValue("gruppe"), gewaehlt), telNein, tap, w.jetzt())
	case tu == "vergessen":
		for _, id := range gewaehlt {
			delete(es, id)
		}
	case tu == "zurueck":
		m = w.telZurueck(r.Context(), innen, es, gewaehlt, tap)
	case tu == "nehmen" || tu == "alle":
		if tu == "alle" {
			gewaehlt = nil
			for _, g := range t.Gruppen {
				for _, v := range g.Mitglieder {
					gewaehlt = append(gewaehlt, v.id())
				}
			}
		} else if g := r.PostFormValue("gruppe"); g != "" { // the members she untied are a no
			telMerken(es, offen, slices.DeleteFunc(telDerGruppe(t, g, nil), func(id string) bool { return slices.Contains(gewaehlt, id) }), telNein, tap, w.jetzt())
		}
		m = w.telNehmen(r.Context(), innen, es, offen, gewaehlt, r.PostForm, tap)
	}
	if err := innen.jsonSchreiben(fachTelefonbuch, es); err != nil && !innen.auf() {
		w.antwort(rw, r, http.StatusLocked, "", saysTelefonbuchHalb)
		return
	} else if err != nil {
		log.Printf("archiv: Fürs Telefonbuch: nicht gespeichert: %v", err)
		w.antwort(rw, r, http.StatusInternalServerError, "", saysUmfeldSpeichern)
		return
	}
	if w.Geaendert != nil {
		w.Geaendert() // the count for Homes
	}
	http.Redirect(rw, r, telefonbuchTabPfad+"&"+url.Values{"getan": {tap}, "m": {m}}.Encode(), http.StatusSeeOther)
}

// telDerGruppe are the ids of the group named g (klar) and of gewaehlt.
func telDerGruppe(t telefonVorschlaege, g string, gewaehlt []string) []string {
	ids := slices.Clone(gewaehlt)
	for _, gr := range t.Gruppen {
		for _, v := range gr.Mitglieder {
			if g != "" && klar(gr.Name) == g {
				ids = append(ids, v.id())
			}
		}
	}
	return ids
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
