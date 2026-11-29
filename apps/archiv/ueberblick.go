package main

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/mdopp/archiv/apps/archiv/tresor"
)

// „Was das Archiv für dich getan hat“ (owner 2026-11-29, point 2 of the
// archive review): at the top of the open workplace one calm card says
// what the archive did since the person's previous opening — the new
// messages per source, the contacts it kept that her phone deleted, the
// newest backup kept for a new phone — each a link to where it is seen,
// an item that is 0 left out. It is made of what the archive has already:
// the import counts (archiv-stand.json, outside the vault, counts only),
// the contact store's marks and letzte/. When she opened last, and the
// counts at that point, lie in the vault (ueberblick.json, the program
// Importe's), so closed nobody can tell when she looked.

var fachUeberblick = Fach{tresor.Nachrichten, "ueberblick.json"}

// ueberblickStand is what the vault keeps of an opening.
type ueberblickStand struct {
	Am     time.Time      `json:"am"`     // the opening
	Summen map[string]int `json:"summen"` // messages per source imported since the vault was made, as far as shown in that session
}

// Ueberblick holds the previous opening's state for this session.
type Ueberblick struct {
	mu      sync.Mutex
	sitzung time.Time        // the session vorher belongs to
	vorher  *ueberblickStand // nil: the first opening since this came
	gemerkt map[string]int   // what this session wrote last
	geladen bool
}

// quellenFolge are the sources in the order the card names them.
var quellenFolge = []struct{ id, name string }{{"whatsapp", "WhatsApp"}, {"mail", "Mail"}, {"signal", "Signal"}, {"sms", "SMS"}}

func summenVon(ein map[string]Eingelesen) map[string]int {
	out := map[string]int{}
	for q, e := range ein {
		if e.Summe > 0 {
			out[q] = e.Summe
		}
	}
	return out
}

// vorherige is the previous opening's state for the session that began
// at seit; it keeps jetzt as this opening's, so the next one counts from
// what this one showed.
func (u *Ueberblick) vorherige(innen Innen, seit time.Time, jetzt map[string]int) *ueberblickStand {
	u.mu.Lock()
	defer u.mu.Unlock()
	if !u.geladen || !u.sitzung.Equal(seit) {
		var v ueberblickStand
		u.vorher, u.gemerkt, u.sitzung, u.geladen = nil, nil, seit, true
		if innen.darf(tresor.Nachrichten, tresor.Lesen) && innen.jsonLesen(fachUeberblick, &v) && !v.Am.Equal(seit) {
			u.vorher = &v
		}
	}
	if (u.gemerkt == nil || !maps.Equal(u.gemerkt, jetzt)) && innen.darf(tresor.Nachrichten, tresor.Schreiben) {
		if innen.jsonSchreiben(fachUeberblick, ueberblickStand{Am: seit, Summen: jetzt}) == nil {
			u.gemerkt = jetzt
		}
	}
	return u.vorher
}

// letzteSicherung is when the newest backup of quelle kept for a new
// phone was made (letzte/, outside the vault, age-encrypted).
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

// sicherungZeile is a source card's line about its kept backup.
func (w *Web) sicherungZeile(b *strings.Builder, quelle string) {
	if t, ok := w.letzteSicherung(quelle); ok {
		fmt.Fprintf(b, `<p>Die neueste Sicherung vom %s liegt für ein neues Handy bereit. <span class=k>In der Homes-App: Mehr → Daten sichern → „Sicherung zurückholen“.</span></p>`, t.Local().Format("02.01.2006"))
	}
}

// geretteteZeile counts the contacts the phone deleted after seit, kept here.
func geretteteZeile(weg []Geloescht, seit time.Time) string {
	n := 0
	for _, g := range weg {
		if g.Am.After(seit) {
			n++
		}
	}
	switch n {
	case 0:
		return ""
	case 1:
		return `<a href="/tresor/quellen#karte-kontakte">1 Kontakt gerettet, den dein Handy gelöscht hat</a>`
	}
	return fmt.Sprintf(`<a href="/tresor/quellen#karte-kontakte">%d Kontakte gerettet, die dein Handy gelöscht hat</a>`, n)
}

// ueberblickKarte is the card; nothing while the program Importe is not
// granted or nothing is to say.
func (w *Web) ueberblickKarte(b *strings.Builder) {
	s, ok := w.Tresor.Sitzung()
	innen, auf := w.P.Importe.offen()
	if !ok || !auf {
		return
	}
	ein, _, _ := w.Protokoll.Kopie()
	vorher := w.ueberblick.vorherige(innen, s.Seit, summenVon(ein))
	var zeilen []string
	seit := time.Time{}
	if vorher != nil {
		seit = vorher.Am
		var teile []string
		gesamt := 0
		for _, q := range quellenFolge {
			if n := ein[q.id].Summe - vorher.Summen[q.id]; n > 0 {
				gesamt += n
				teile = append(teile, q.name+" "+tausender(n))
			}
		}
		if gesamt > 0 {
			was := map[bool]string{true: "neue Nachricht", false: "neue Nachrichten"}[gesamt == 1]
			zeilen = append(zeilen, fmt.Sprintf(`<a href="%s">%s %s</a> <span class=k>%s</span>`, msgvaultEingang, tausender(gesamt), was, esc(strings.Join(teile, ", "))))
		}
	}
	if a := w.Abgleich; a.Eingerichtet() {
		if z := geretteteZeile(a.Stand().Kontakte.Weg, seit); z != "" {
			zeilen = append(zeilen, z)
		}
	}
	for _, q := range []struct{ id, name string }{{"signal", "Signal"}, {"whatsapp", "WhatsApp"}} {
		if t, ok := w.letzteSicherung(q.id); ok {
			zeilen = append(zeilen, fmt.Sprintf(`<a href="/tresor/quellen#karte-%s">%s-Sicherung vom %s liegt für ein neues Handy bereit</a>`, q.id, q.name, t.Local().Format("02.01.")))
		}
	}
	if len(zeilen) == 0 {
		return
	}
	titel, unter := "Was dein Archiv für dich bewahrt", "Ab dem nächsten Öffnen steht hier, was seitdem dazukam."
	if vorher != nil {
		titel, unter = "Seit dem letzten Mal", "Zuletzt geöffnet am "+datum(vorher.Am)+"."
	}
	fmt.Fprintf(b, `<section class=karte id=ueberblick data-live><h2>%s</h2><ul><li>%s</li></ul><p class=k>%s</p></section>`, esc(titel), strings.Join(zeilen, "</li><li>"), esc(unter))
}
