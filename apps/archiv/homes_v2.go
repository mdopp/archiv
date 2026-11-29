package main

import (
	"cmp"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mdopp/archiv/apps/archiv/tresor"
)

// Contract 2 (homes ADR 0005 §3, §4, §7; laib docs/DATA.md flows 34, 35),
// all with X-Homes-Plugin-Key: GET /homes/v2 is contract 1 plus bericht,
// counts, dates and fixed texts, each row dated, never a name (outside the
// vault always, computed inside only while open), and zeichen, HMAC over
// "archiv-bericht-1." + bericht's bytes as sent. GET /homes/v2/vorschlaege
// is live, only while open and „Vorschläge in Homes zeigen“ is granted
// (else 423 {"zu": true}): a source class as the reason, never an excerpt,
// a title, a count or a third name; an opaque HMAC id. POST
// /homes/v2/entscheiden takes her decisions, form d (JSON {person, am,
// nonce, ids: [{id, antwort}]}) and s (HMAC over "archiv-entscheid-1." +
// d), two minutes, each nonce once.

const (
	homesV2Pfad      = "/homes/v2"
	berichtVersion   = "archiv-bericht-1."
	entscheidVersion = "archiv-entscheid-1."
	vorschlagVersion = "archiv-vorschlag-1."
	vorschlaegeSeite = 50
	entscheidFrist   = 2 * time.Minute
)

// homesBericht is what the archive publishes (flow 34).
type homesBericht struct {
	Version  int            `json:"version"`
	Stand    time.Time      `json:"stand"`
	Offen    bool           `json:"offen"`
	OffenBis *time.Time     `json:"offen_bis,omitempty"`
	Zeilen   []berichtZeile `json:"zeilen"`
}

type berichtZeile struct {
	ID    string    `json:"id"`
	Zahl  *int      `json:"zahl,omitempty"`
	Datum string    `json:"datum,omitempty"` // YYYY-MM-DD
	Text  string    `json:"text"`
	Link  string    `json:"link,omitempty"`
	Stand time.Time `json:"stand"`
}

type homesAntwort2 struct {
	homesAntwort
	Bericht json.RawMessage `json:"bericht"`
	Zeichen string          `json:"zeichen"`
}

// homesVorschlag is one live row (flow 35).
type homesVorschlag struct {
	ID         string                    `json:"id"`
	Art        string                    `json:"art"`
	X          uebernahmeEnde            `json:"x"`
	Y          *uebernahmeEnde           `json:"y,omitempty"`
	Rolle      string                    `json:"rolle,omitempty"`
	Gruppe     string                    `json:"gruppe,omitempty"`
	Ueber      string                    `json:"ueber,omitempty"`
	Zusatz     string                    `json:"zusatz,omitempty"`
	Vorher     string                    `json:"vorher,omitempty"`
	Geburtstag string                    `json:"geburtstag,omitempty"`
	Ort        string                    `json:"ort,omitempty"`
	Firma      string                    `json:"firma,omitempty"`
	Stufe      string                    `json:"stufe,omitempty"`
	Zuletzt    string                    `json:"zuletzt,omitempty"`
	Quelle     string                    `json:"quelle,omitempty"`
	Warum      string                    `json:"warum,omitempty"` // the archive's evidence page
	tu         func(Innen, string) error // deciding it, never sent
}

func (w *Web) homesV2(rw http.ResponseWriter, r *http.Request) {
	switch strings.TrimPrefix(r.URL.Path, homesV2Pfad) {
	case "":
		if w.homesDarf(rw, r, http.MethodGet, r.URL.Query().Get("person")) {
			b, _ := json.Marshal(w.bericht())
			homesJSON(rw, http.StatusOK, homesAntwort2{homesAntwort: w.homesKopf(2), Bericht: b, Zeichen: homesZeichen(w.HomesSecret, berichtVersion, string(b))})
		}
	case "/vorschlaege":
		if w.homesDarf(rw, r, http.MethodGet, r.URL.Query().Get("person")) {
			w.vorschlaegeV2(rw, r)
		}
	case "/entscheiden":
		w.entscheidenV2(rw, r)
	default:
		jsonFehler(rw, http.StatusNotFound, "Gibt es nicht.")
	}
}

func homesZeichen(secret, version, d string) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(version + d))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// bericht is the report as it stands now.
func (w *Web) bericht() homesBericht {
	jetzt, basis := w.jetzt().UTC(), w.basis()
	b := homesBericht{Version: 1, Stand: jetzt, Zeilen: []berichtZeile{}}
	zahl := func(id string, n int, text, link string, stand time.Time) {
		if n > 0 {
			b.Zeilen = append(b.Zeilen, berichtZeile{ID: id, Zahl: &n, Text: text, Link: link, Stand: stand.UTC()})
		}
	}
	ein, _, _ := w.Protokoll.Kopie()
	for _, q := range [][2]string{{"whatsapp", "WhatsApp-Nachrichten"}, {"signal", "Signal-Nachrichten"}, {"sms", "SMS"}, {"mail", "Mails"}} {
		zahl("nachrichten."+q[0], ein[q[0]].Summe, q[1]+" gesichert", basis+"/tresor", ein[q[0]].Am)
	}
	for _, q := range [][2]string{{"signal", "Signal"}, {"whatsapp", "WhatsApp"}} {
		if t, ok := w.letzteSicherung(q[0]); ok {
			b.Zeilen = append(b.Zeilen, berichtZeile{ID: "sicherung." + q[0], Datum: t.Local().Format("2006-01-02"),
				Text: q[1] + "-Sicherung für ein neues Handy", Link: basis + "/tresor/quellen#karte-" + q[0], Stand: t.UTC()})
		}
	}
	zahl("briefkasten", briefkastenStand(w.Briefkasten.Post).Wartend, "Pakete warten aufs Öffnen", basis+"/tresor", jetzt)
	if s, ok := w.Tresor.Sitzung(); ok && w.Tresor.Stand().Zustand == Offen {
		b.Offen, b.OffenBis = true, &s.Bis
		if a := w.Abgleich; a.Eingerichtet() && w.P.Importe.auf() {
			zahl("kontakte.gerettet", len(a.Stand().Kontakte.Weg), "Kontakte gerettet, die dein Handy gelöscht hat", basis+"/tresor/quellen#karte-kontakte", jetzt)
		}
		if innen, auf := w.P.Aufgaben.offen(); auf {
			_, v, _ := w.homesZahlen(innen)
			zahl("vorschlaege", v, "Vorschläge aus deinem Archiv", basis+"/tresor", jetzt)
		}
	}
	return b
}

// letzteSicherung is when the newest backup of quelle kept for a new
// phone was made (letzte/, outside the vault: its file dates).
func (w *Web) letzteSicherung(quelle string) (time.Time, bool) {
	if w.Letzte == "" {
		return time.Time{}, false
	}
	dir := filepath.Join(w.Letzte, quelle)
	if quelle == "whatsapp" {
		dir = filepath.Join(dir, "Databases")
	}
	es, _ := os.ReadDir(dir)
	var neu time.Time
	for _, e := range es {
		if fi, err := e.Info(); err == nil && fi.Mode().IsRegular() && fi.ModTime().After(neu) {
			neu = fi.ModTime()
		}
	}
	return neu, !neu.IsZero()
}

// vorschlaegeV2 answers one page of art's live rows.
func (w *Web) vorschlaegeV2(rw http.ResponseWriter, r *http.Request) {
	innen, auf := w.P.Vorschlaege.offen()
	if !auf || w.Tresor.Stand().Zustand != Offen {
		homesJSON(rw, http.StatusLocked, map[string]bool{"zu": true})
		return
	}
	alle, ok := w.vorschlaegeVon(innen, r.URL.Query().Get("art"))
	if !ok {
		jsonFehler(rw, http.StatusBadRequest, "Diese Art gibt es nicht.")
		return
	}
	nach, _ := strconv.Atoi(r.URL.Query().Get("nach"))
	nach = min(max(nach, 0), len(alle))
	bis := min(nach+vorschlaegeSeite, len(alle))
	out := struct {
		Zeilen []homesVorschlag `json:"zeilen"`
		Weiter string           `json:"weiter,omitempty"`
	}{Zeilen: alle[nach:bis]}
	if bis < len(alle) {
		out.Weiter = strconv.Itoa(bis)
	}
	homesJSON(rw, http.StatusOK, out)
}

// vorschlagArten make the live rows of each kind.
var vorschlagArten = map[string]func(w *Web, innen Innen, n *Netz, dazu func(homesVorschlag, string)){
	"beziehung": func(w *Web, _ Innen, n *Netz, dazu func(homesVorschlag, string)) {
		for _, e := range n.ErkannteBeziehungen() {
			x, y, y2 := e.X.ID, e.Y.ID, n.ende(e.Y.ID)
			v := homesVorschlag{X: n.ende(x), Y: &y2, Rolle: e.Art, Quelle: cmp.Or(map[string]string{"name": "karte"}[e.Quelle], "nachrichten"),
				Warum: w.basis() + kanteVon(x, y, vonErkannt), tu: func(i Innen, a string) error { return w.paarSagen(i, x, y, a, e.Quelle == "wir") }}
			dazu(v, paarKey(x, y)+"|"+e.Art)
		}
	},
	"karte": func(w *Web, _ Innen, n *Netz, dazu func(homesVorschlag, string)) {
		for _, g := range n.GeburtstagVorschlaege() {
			id, tag := g.Wer.ID, g.Tag
			dazu(homesVorschlag{X: n.ende(id), Geburtstag: tag, Quelle: "nachrichten", tu: func(i Innen, a string) error {
				return janein(a, func(ja bool) error { return w.Umfeld.GeburtstagSagen(i, id, tag, ja, false) })
			}}, "geb|"+id+"|"+tag)
		}
		for _, h := range n.HerkunftVorschlaege() {
			id, feld, wert := h.Wer.ID, h.Feld, h.Wert
			v := homesVorschlag{X: n.ende(id), Quelle: "mail", Firma: wert, tu: func(i Innen, a string) error {
				return janein(a, func(ja bool) error { return w.Umfeld.HerkunftSagen(i, id, feld, wert, ja, false) })
			}}
			if feld == feldOrt {
				v.Ort, v.Firma = wert, ""
			}
			dazu(v, "herkunft|"+id+"|"+feld+"|"+klar(wert))
		}
	},
	"telefonbuch": func(w *Web, innen Innen, _ *Netz, dazu func(homesVorschlag, string)) {
		t, _, _ := w.telefonbuchStand(innen)
		for _, tv := range t.alle() {
			z, id := tv.Zeile, tv.id()
			v := homesVorschlag{X: uebernahmeEnde{Name: z.Name, Handy: z.UID}, Vorher: z.Vorher, Quelle: "gruppe", tu: func(i Innen, a string) error { return w.telSagen(i, id, a) }}
			switch z.Art {
			case telGruppe:
				v.Gruppe = z.Nachher
			case telUeber:
				v.Ueber, v.Quelle = z.Nachher, "nachrichten"
			default:
				v.Zusatz = z.Nachher
			}
			dazu(v, id)
		}
	},
	// Steht nahe and Lange nichts gehört (§7): a step and a coarse „zuletzt“, never a count
	"naehe": func(w *Web, _ Innen, n *Netz, dazu func(homesVorschlag, string)) {
		ich, still := n.Ich(), map[string]time.Time{}
		for _, s := range n.Stille() {
			still[s.Mit.ID] = s.Zuletzt
		}
		for i, v := range n.Nahe(ich, 1<<30) {
			if ich == "" || i == 4*vorschlaegeSeite {
				break
			}
			if v.Kante.stufe() != stufeBekannt && !v.Mit.Tot {
				z := homesVorschlag{X: n.ende(v.Mit.ID), Stufe: v.Kante.Stufe(), Warum: w.basis() + kanteVon(ich, v.Mit.ID, "")}
				if t, da := still[v.Mit.ID]; da {
					z.Zuletzt = map[bool]string{true: "seit Jahren", false: "seit über zwei Jahren"}[w.jetzt().Sub(t) > 3*365*24*time.Hour]
				}
				dazu(z, v.Mit.ID)
			}
		}
	},
}

// vorschlaegeVon are all live rows of art, as innen may read them.
func (w *Web) vorschlaegeVon(innen Innen, art string) ([]homesVorschlag, bool) {
	f, ok := vorschlagArten[art]
	out := []homesVorschlag{}
	if n := w.Umfeld.NetzFuer(innen); ok && (n != nil || art == "telefonbuch") {
		f(w, innen, n, func(v homesVorschlag, schluessel string) {
			v.Art, v.ID = art, homesZeichen(w.HomesSecret, vorschlagVersion, art+"|"+schluessel)[:22]
			out = append(out, v)
		})
	}
	return out, ok
}

func (w *Web) basis() string { return strings.TrimRight(w.PublicURL, "/") }

// ende is node id for Homes: its name and its cards' UIDs.
func (n *Netz) ende(id string) uebernahmeEnde {
	n.mu.Lock()
	defer n.mu.Unlock()
	h, p := n.karten(id)
	return uebernahmeEnde{Name: n.knoten[id].Name, Haushalt: h, Handy: p}
}

var errAntwort = errors.New("diese Antwort gibt es nicht")

// janein maps ja and nein to f; später and weiß nicht keep nothing.
func janein(a string, f func(bool) error) error {
	switch a {
	case "ja", "nein":
		return f(a == "ja")
	case "spaeter", "weissnicht":
		return nil
	}
	return errAntwort
}

// paarSagen keeps „Weiß ich nicht“ and „Später“ on the pair, and a
// couple's nein (wir); ja needs no record (Homes wrote the fact, the next
// round reads it in the book), another nein Homes keeps as the row's id.
func (w *Web) paarSagen(innen Innen, x, y, a string, wir bool) error {
	switch {
	case wir && a == "nein":
		return w.Umfeld.PaarVerwerfen(innen, x, y)
	case a == "weissnicht" || a == "spaeter":
		_, err := w.Umfeld.Beantworten(innen, x, y, map[string]string{"weissnicht": artWeissNicht, "spaeter": artSpaeter}[a])
		return err
	}
	return janein(a, func(bool) error { return nil })
}

// telSagen keeps what she decided on a phone-book line in Homes.
func (w *Web) telSagen(innen Innen, id, a string) error {
	return janein(a, func(ja bool) error {
		t, es, ok := w.telefonbuchStand(innen)
		if !ok {
			return errUmfeldZu
		}
		offen := map[string]telVorschlag{}
		for _, v := range t.alle() {
			offen[v.id()] = v
		}
		telMerken(es, offen, []string{id}, map[bool]string{true: telGenommen, false: telNein}[ja], "homes", w.jetzt())
		return innen.jsonSchreiben(fachTelefonbuch, es)
	})
}

type entscheidPaket struct {
	Person string    `json:"person"`
	Am     time.Time `json:"am"`
	Nonce  string    `json:"nonce"`
	IDs    []struct {
		ID      string `json:"id"`
		Antwort string `json:"antwort"`
	} `json:"ids"`
}

// nonces are the decisions' nonces of the last entscheidFrist.
var nonces = struct {
	sync.Mutex
	m map[string]time.Time
}{m: map[string]time.Time{}}

func nonceNeu(n string, jetzt time.Time) bool {
	nonces.Lock()
	defer nonces.Unlock()
	for k, t := range nonces.m {
		if jetzt.Sub(t) > 2*entscheidFrist {
			delete(nonces.m, k)
		}
	}
	if _, da := nonces.m[n]; da || n == "" {
		return false
	}
	nonces.m[n] = jetzt
	return true
}

// entscheidenV2 takes her decisions from Homes: per id done, or why not.
func (w *Web) entscheidenV2(rw http.ResponseWriter, r *http.Request) {
	d, s := r.PostFormValue("d"), r.PostFormValue("s")
	var p entscheidPaket
	raw, err := base64.RawURLEncoding.DecodeString(d)
	if err == nil {
		err = json.Unmarshal(raw, &p)
	}
	if !w.homesDarf(rw, r, http.MethodPost, p.Person) {
		return
	}
	jetzt := w.jetzt()
	if err != nil || !hmac.Equal([]byte(s), []byte(homesZeichen(w.HomesSecret, entscheidVersion, d))) ||
		jetzt.Sub(p.Am) > entscheidFrist || p.Am.Sub(jetzt) > entscheidFrist || !nonceNeu(p.Nonce, jetzt) {
		jsonFehler(rw, http.StatusForbidden, "Nicht von Homes, zu alt oder schon da gewesen.")
		return
	}
	innen, auf := w.P.Vorschlaege.offen()
	if !auf || !innen.darf(tresor.Beziehungen, tresor.Schreiben) {
		homesJSON(rw, http.StatusLocked, map[string]bool{"zu": true})
		return
	}
	offen := map[string]homesVorschlag{}
	for _, art := range []string{"beziehung", "karte", "telefonbuch"} {
		vs, _ := w.vorschlaegeVon(innen, art)
		for _, v := range vs {
			offen[v.ID] = v
		}
	}
	erg := map[string]string{}
	for _, e := range p.IDs {
		v, da := offen[e.ID]
		switch {
		case !da:
			erg[e.ID] = "weg"
		case v.tu(innen, e.Antwort) != nil:
			erg[e.ID] = "fehler"
		default:
			erg[e.ID] = "ok"
		}
	}
	if w.Geaendert != nil {
		w.Geaendert()
	}
	homesJSON(rw, http.StatusOK, map[string]any{"ergebnis": erg})
}

// zurueckNach is the Homes page the opening returns to: only an https
// address on Homes' own host (www. of the archive's domain, ADR 0005 §8).
func (w *Web) zurueckNach(z string) string {
	u, err := url.Parse(z)
	a, err2 := url.Parse(w.PublicURL)
	if z == "" || err != nil || err2 != nil || u.Scheme != "https" || u.User != nil {
		return ""
	}
	domain, ok := strings.CutPrefix(a.Hostname(), "archiv.")
	if !ok || u.Host != "www."+domain {
		return ""
	}
	return u.String()
}
