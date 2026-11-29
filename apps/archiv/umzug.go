package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/mdopp/archiv/apps/archiv/tresor"
)

// „Antworten nach Homes übernehmen“ (homes ADR 0005 §6, decision 5): one
// tap sends her stated relations, the persons without a card and her
// „verstorben“ marks to her book „Familie“ in Homes (familie.Umzug), as
// Eintragen's packet with ziel "familie" and personen, an end without a
// card {name, hand: <node id>}; Homes writes each part once. A month after
// (umfeld/umzug.json) a round deletes them here; Weiß ich nicht, Später stay.

const (
	umzugPfad   = "/tresor/umzug"
	umzugFrist  = 30 * 24 * time.Hour
	saysUmzug   = "Deine Antworten, die Menschen, die du selbst angelegt hast, und wer verstorben ist, kommen in dein Adressbuch „Familie“ in Homes, nur für dich. Dein Archiv hält sie danach noch einen Monat und löscht sie dann hier."
	saysUmzugOK = "Nach Homes übernommen: %d neu. Dein Archiv löscht sie hier am %s."
)

var fachUmzug = Fach{tresor.Beziehungen, "umfeld/umzug.json"}

type umzugStand struct {
	Am        time.Time `json:"am"`
	Neu       int       `json:"neu"`
	Geloescht time.Time `json:"geloescht,omitempty"`
}

type umzugPerson struct {
	uebernahmeEnde
	Tot string `json:"tot,omitempty"`
}

// Umzug is what the move sends: her stated relations, the persons without
// a card they name or she made, and her marks; n.mu is taken.
func (n *Netz) Umzug() (zs []uebernahmeZeile, ps []umzugPerson) {
	n.mu.Lock()
	defer n.mu.Unlock()
	ende := func(id string) uebernahmeEnde {
		h, p := n.karten(id)
		return uebernahmeEnde{Name: n.knoten[id].Name, Haushalt: h, Handy: p, Hand: map[bool]string{true: id}[h == "" && p == ""]}
	}
	wer := map[string]bool{}
	for key, a := range n.antworten {
		x, y, _ := strings.Cut(key, "|")
		if a.X == y {
			x, y = y, x
		}
		if _, dx := n.knoten[x]; dx && slices.Contains(arten, a.Art) && n.knoten[y].ID != "" {
			z := uebernahmeZeile{X: ende(x), Y: ende(y), Art: a.Art}
			wer[x], wer[y], zs = wer[x] || z.X.Hand != "", wer[y] || z.Y.Hand != "", append(zs, z)
		}
	}
	for id := range n.angelegt {
		wer[id] = true
	}
	for id := range n.verstorben {
		wer[id] = wer[id] || n.knoten[id].ID != ""
	}
	for id, mit := range wer {
		if mit && n.knoten[id].ID != "" {
			ps = append(ps, umzugPerson{ende(id), map[bool]string{true: "ja"}[!n.verstorben[id].IsZero()]})
		}
	}
	return zs, ps
}

// umzugPost sends the move, and keeps when.
func (w *Web) umzugPost(rw http.ResponseWriter, r *http.Request) {
	innen, ok := w.P.Stammbaum.offen()
	n := w.Umfeld.NetzFuer(innen)
	if !ok || n == nil || !innen.darf(tresor.Beziehungen, tresor.Schreiben) {
		w.antwort(rw, r, http.StatusLocked, "", saysZu)
		return
	}
	zs, ps := n.Umzug()
	d, s := homesSignieren(w.HomesSecret, uebernahmeVersion, uebernahmePaket{Person: w.Person, Am: w.jetzt().UTC(), Nonce: zufallHex() + zufallHex(), Zeilen: zs, Ziel: "familie", Personen: ps})
	ctx, aus := context.WithTimeout(r.Context(), time.Minute) // many cards take longer than one line
	defer aus()
	b, err := w.homesPosten(ctx, uebernahmePfad, d, s)
	if err != nil {
		log.Printf("archiv: Umzug nach Homes: %v", err)
		w.antwort(rw, r, http.StatusBadGateway, "", "Homes hat die Antworten gerade nicht genommen. Versuch es gleich noch einmal; nichts ist verloren.")
		return
	}
	var a struct{ Neu int }
	var st umzugStand
	json.Unmarshal(b, &a)
	innen.jsonLesen(fachUmzug, &st)
	st.Am = cmp.Or(st.Am, w.jetzt())
	if st.Neu += a.Neu; innen.jsonSchreiben(fachUmzug, st) != nil {
		log.Printf("archiv: Umzug: when it went is not kept")
	}
	http.Redirect(rw, r, "/tresor?tab=fragen&m=umzug", http.StatusSeeOther)
}

// umzugKarte is the Fragen tab's card for the move, until it is deleted here.
func (w *Web) umzugKarte(b *strings.Builder) {
	innen, ok := w.P.Stammbaum.offen()
	var st umzugStand
	if !ok || !w.homesVerbunden() || innen.jsonLesen(fachUmzug, &st) && !st.Geloescht.IsZero() {
		return
	}
	satz, wort, klasse := saysUmzug, "Antworten nach Homes übernehmen", "voll"
	if !st.Am.IsZero() {
		satz, wort, klasse = fmt.Sprintf(saysUmzugOK, st.Neu, datum(st.Am.Add(umzugFrist))[:10]), "Noch einmal senden", "leise"
	}
	fmt.Fprintf(b, `<section class=karte id=umzug><h2>Antworten nach Homes übernehmen</h2><p>%s</p><form method=post action="%s">%s</form></section>`, esc(satz), umzugPfad, knopf(wort, "Überträgt …", klasse))
}

// umzugAufraeumen deletes, a month after the move, what moved.
func (u *Umfeld) umzugAufraeumen(innen Innen, jetzt time.Time) {
	var st umzugStand
	if !innen.jsonLesen(fachUmzug, &st) || st.Am.IsZero() || !st.Geloescht.IsZero() || jetzt.Sub(st.Am) < umzugFrist {
		return
	}
	alle := map[string]antwort{}
	innen.jsonLesen(fachAntworten, &alle)
	maps.DeleteFunc(alle, func(_ string, a antwort) bool { return slices.Contains(arten, a.Art) })
	st.Geloescht = jetzt
	for _, err := range []error{innen.jsonSchreiben(fachAntworten, alle), innen.jsonSchreiben(fachAngelegt, map[string]handPerson{}),
		innen.jsonSchreiben(fachVerstorben, map[string]time.Time{}), innen.jsonSchreiben(fachUmzug, st)} {
		if err != nil {
			log.Printf("archiv: Umzug: not deleted after a month: %v", err)
			return
		}
	}
	log.Printf("archiv: Umzug: a month after the move, its relations, hand persons and marks are deleted in the vault")
}
