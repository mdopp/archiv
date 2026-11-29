package main

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/mdopp/archiv/apps/archiv/tresor"
)

// The archive is Homes' first plugin (homes ADR 0003, archiv ADR 0001 §4,
// homes#375): Laib registers it with Homes, and Homes reads the contract
// here, with ARCHIV_HOMES_SECRET:
//
//	GET /homes/v1?person=<person>   (X-Homes-Plugin-Key) → contract 1 as JSON
//
// Its name, icon and link always; its tasks only while the vault is open,
// computed by the program „Aufgaben für Homes“ with its own key and only
// the areas it reads. They leave the vault as counts, never a name (owner
// 2026-11-29; until then also with the next question's text, chosen
// 2026-11-15, laib docs/DATA.md), and the person sees it when granting the
// program its areas. Closed, the answer has no tasks, and Homes keeps the
// ones it got last; the archive keeps nothing of them outside the vault.

const (
	homesVertragPfad = "/homes/v1"
	homesKeyHeader   = "X-Homes-Plugin-Key"
)

// homesAntwort is contract 1 (homes internal/plugin, testdata/vertrag-v1.json).
type homesAntwort struct {
	Vertrag  int             `json:"vertrag"`
	Name     string          `json:"name"`
	Icon     string          `json:"icon"`
	Link     string          `json:"link"`
	Zeile    string          `json:"zeile"`
	Aufgaben *[]homesAufgabe `json:"aufgaben,omitempty"`
}

type homesAufgabe struct {
	ID    string `json:"id"`
	Titel string `json:"titel"`
	Warum string `json:"warum,omitempty"`
	Link  string `json:"link"`
	Art   string `json:"art,omitempty"`
}

const (
	saysHomesZeile  = "Deine Nachrichten, Kontakte und Mails, gesichert und durchsuchbar"
	saysHomesWartet = "Das wartet in deinem Archiv, bis du es öffnest."
)

// homesDarf checks Homes' key, the method and that person is this
// archive's; false: answered.
func (w *Web) homesDarf(rw http.ResponseWriter, r *http.Request, methode, person string) bool {
	if w.HomesSecret == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get(homesKeyHeader)), []byte(w.HomesSecret)) != 1 {
		jsonFehler(rw, http.StatusUnauthorized, saysNichtAngemeldet)
		return false
	}
	if r.Method != methode {
		jsonFehler(rw, http.StatusMethodNotAllowed, "Nur "+methode+".")
		return false
	}
	if person != w.Person { // this archive is its person's only
		jsonFehler(rw, http.StatusForbidden, saysNichtDeins)
		return false
	}
	return true
}

// homesKopf is contract 1's answer (v 1 or 2: the same fields).
func (w *Web) homesKopf(v int) homesAntwort {
	basis := strings.TrimRight(w.PublicURL, "/")
	a := homesAntwort{Vertrag: v, Name: "Dein Archiv", Icon: "archiv", Link: basis + "/tresor", Zeile: saysHomesZeile}
	if as, ok := w.homesAufgaben(basis); ok {
		a.Aufgaben = &as
	}
	return a
}

func (w *Web) homesVertrag(rw http.ResponseWriter, r *http.Request) {
	if w.homesDarf(rw, r, http.MethodGet, r.URL.Query().Get("person")) {
		homesJSON(rw, http.StatusOK, w.homesKopf(1))
	}
}

func homesJSON(rw http.ResponseWriter, code int, v any) {
	rw.Header().Set("Content-Type", "application/json; charset=utf-8")
	rw.Header().Set("Cache-Control", "no-store")
	rw.WriteHeader(code)
	json.NewEncoder(rw).Encode(v)
}

// homesAufgaben are the person's tasks, worked out in the open vault by
// the program „Aufgaben für Homes“: a missing key, and one row that says
// exactly what waits (owner 2026-11-29): „Archiv: 3 Fragen, 12 Vorschläge,
// 4 zum Aufräumen“ — the open questions, the suggestions (Beziehungen and
// Fürs Telefonbuch) and what the Datenpfleger found, as counts only, never
// a name; its tap opens the archive. false while the vault is closed or
// the program has no grant: Homes keeps what it had.
func (w *Web) homesAufgaben(basis string) ([]homesAufgabe, bool) {
	innen, auf := w.P.Aufgaben.offen()
	if !auf {
		return nil, false
	}
	out := []homesAufgabe{}
	if len(w.fehlendeSchluessel(true)) > 0 {
		out = append(out, homesAufgabe{ID: "schluessel", Titel: "Im Archiv fehlt ein Schlüssel", Warum: "Ohne ihn kommt nicht alles in dein Archiv.",
			Link: basis + "/tresor/quellen", Art: "schluessel"})
	}
	fragen, vorschlaege, aufraeumen := w.homesZahlen(innen)
	var teile []string
	for _, x := range []struct {
		n          int
		eins, mehr string
	}{{fragen, "Frage", "Fragen"}, {vorschlaege, "Vorschlag", "Vorschläge"}, {aufraeumen, "zum Aufräumen", "zum Aufräumen"}} {
		if x.n > 0 {
			teile = append(teile, anzahl(x.n, x.eins, x.mehr))
		}
	}
	if len(teile) > 0 {
		out = append(out, homesAufgabe{ID: "wartet", Titel: "Archiv: " + strings.Join(teile, ", "), Warum: saysHomesWartet, Link: basis + "/tresor"})
	}
	return out, true
}

// homesZahlen are what waits in the open vault, as innen may count it:
// the open questions, the suggestions (Beziehungen and Fürs Telefonbuch),
// what the Datenpfleger found.
func (w *Web) homesZahlen(innen Innen) (fragen, vorschlaege, aufraeumen int) {
	n := w.Umfeld.NetzFuer(innen)
	if n != nil {
		fragen, vorschlaege = len(n.Fragen()), n.Erkannt(w.Umfeld.Stand(), w.Umfeld.modellDa()).Vorschlaege()
	}
	if t, _, ok := w.telefonbuchStand(innen); ok && w.P.Telefonbuch.auf() {
		vorschlaege += t.Zahl()
	}
	if innen.darf(tresor.Kontakte, tresor.Lesen) && innen.darf(tresor.Notizen, tresor.Lesen) {
		aufraeumen = w.pflege.zaehlen(innen, n, w.jetzt(), false)
	}
	return fragen, vorschlaege, aufraeumen
}
