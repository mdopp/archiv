package main

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/mdopp/archiv/apps/archiv/tresor"
)

// What the person grants, and what the programs did with it (archiv ADR
// 0001 §3). The closed page says one line, „Alles wie immer · ändern“
// (owner 2026-11-29, decision 7): the opening grants her kept choice. It
// asks with a box per program, area and right only at her first opening
// and when a program came that her choice does not name yet, once.
// /tresor/freigaben is where she changes the choice (for the next
// opening), and, while open, this session's grants and its protocol.

const freigabenPfad = "/tresor/freigaben"

const (
	saysFreigabenWozu    = "Beim Öffnen erlaubst du jedem Programm deines Archivs nur die Bereiche, die hier angekreuzt sind, für diese eine Sitzung. Abschließen beendet alle Erlaubnisse sofort."
	saysFreigabenErst    = "Beim ersten Öffnen fragt dein Archiv einmal, welches Programm was darf. Danach öffnet es wie immer; ändern kannst du es unter Freigaben."
	saysFreigabenNeu     = "Neu dabei: %s. Sieh einmal nach, ob es das darf; danach öffnet dein Archiv wieder wie immer."
	saysFreigabenAnders  = "Was du hier änderst, gilt ab dem nächsten Öffnen: Speichere es, schließ das Archiv ab und öffne es wieder."
	saysFreigabenFertig  = "Gespeichert. Das gilt ab dem nächsten Öffnen."
	saysNichtFreigegeben = "Das hast du diesem Programm in dieser Sitzung nicht erlaubt. Erlaube es unter Freigaben, dann schließ das Archiv ab und öffne es wieder."
)

// freigabenKurz is the kept choice in a few words.
func (w *Web) freigabenKurz(erst bool) string {
	f := w.Freigaben.Letzte()
	alle, gewaehlt := 0, 0
	for _, p := range programme {
		alle += len(p.will)
	}
	for _, r := range f {
		gewaehlt += len(r)
	}
	switch {
	case erst:
		return "Alle Programme dürfen, was sie brauchen"
	case gewaehlt < alle:
		return "Wie immer, mit Einschränkungen"
	}
	return "Alles wie immer"
}

// freigabenWahl is the closed page's line, or once its boxes (fragt): they
// belong to the password form (form=mit-passwort); the passkey's form
// takes them along. Without them the opening grants the kept choice.
func (w *Web) freigabenWahl() (html string, fragt bool) {
	erst, neue := w.Freigaben.offen()
	if !erst && len(neue) == 0 {
		return fmt.Sprintf(`<p class=k id=freigaben>%s · <a href="%s">ändern</a></p>`, esc(w.freigabenKurz(false)), freigabenPfad), false
	}
	satz := saysFreigabenErst
	if !erst {
		satz = fmt.Sprintf(saysFreigabenNeu, strings.Join(neue, ", "))
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<details class=freigaben id=freigaben open><summary>Freigaben: %s</summary><p class=k>%s %s</p>`, esc(w.freigabenKurz(erst)), esc(satz), esc(saysFreigabenWozu))
	w.freigabenHaken(&b, "mit-passwort")
	b.WriteString(`</details>`)
	return b.String(), true
}

// freigabenHaken are the boxes, ticked as kept, for the form named form.
func (w *Web) freigabenHaken(b *strings.Builder, form string) {
	f := w.Freigaben.Letzte()
	fmt.Fprintf(b, `<input type=hidden name=freigaben value=1 form=%s>`, form)
	for _, p := range programme {
		fmt.Fprintf(b, `<fieldset><legend><b>%s</b></legend><p class=k>%s</p>`, esc(p.name), esc(p.wozu))
		for _, ber := range tresor.Bereiche {
			x := p.will[ber]
			if x == 0 {
				continue
			}
			fmt.Fprintf(b, `<p class=zeile>%s`, esc(bereichNamen[ber]))
			for _, rr := range []struct {
				r     tresor.Recht
				k, wo string
			}{{l, "l", "lesen"}, {s, "s", "schreiben"}} {
				if !x.Hat(rr.r) {
					continue
				}
				an := ""
				if f[p.id][ber].Hat(rr.r) {
					an = " checked"
				}
				fmt.Fprintf(b, ` <label class=haken><input type=checkbox form=%s name="f.%s.%s.%s" value=1%s> %s</label>`, form, esc(p.id), esc(string(ber)), rr.k, an, rr.wo)
			}
			b.WriteString(`</p>`)
		}
		b.WriteString(`</fieldset>`)
	}
}

// freigabenMerken keeps a changed choice for the next opening.
func (w *Web) freigabenMerken(rw http.ResponseWriter, r *http.Request) {
	if r.PostFormValue("freigaben") != "" {
		w.Freigaben.ausFormular(r)
	}
	http.Redirect(rw, r, freigabenPfad+"?m=freigaben", http.StatusSeeOther)
}

// freigabenZeile is the open workplace's quiet line to this session's grants.
func freigabenZeile(b *strings.Builder) {
	fmt.Fprintf(b, `<p class=weiter-in><a class=leise href="%s">Was die Programme in dieser Sitzung dürfen ›</a></p>`, freigabenPfad)
}

// freigabenSeite: this session's grants, and its protocol.
func (w *Web) freigabenSeite(rw http.ResponseWriter, r *http.Request) {
	var b strings.Builder
	if r.URL.Query().Get("m") == "freigaben" {
		meldungenText(&b, saysFreigabenFertig, "")
	}
	b.WriteString(`<section class=karte><h2>Was die Programme dürfen</h2><form method=post action="` + freigabenPfad + `" id=freigaben-wahl class=feld>`)
	fmt.Fprintf(&b, `<p class=k>%s %s</p>`, esc(saysFreigabenWozu), esc(saysFreigabenAnders))
	w.freigabenHaken(&b, "freigaben-wahl")
	b.WriteString(knopf("Speichern", "Speichert …", "voll") + `</form></section>`)
	s, ok := w.Tresor.Sitzung()
	if !ok {
		seite(rw, http.StatusOK, "Freigaben", b.String(), "")
		return
	}
	fmt.Fprintf(&b, `<section class=karte><h2>Diese Sitzung</h2><p>Geöffnet um %s, endet spätestens um %s.</p><ul>`, esc(uhrzeit(s.Seit)), esc(uhrzeit(s.Bis)))
	for _, p := range programme {
		var teile []string
		for _, ber := range tresor.Bereiche {
			if x := s.Freigaben[p.id][ber]; x != 0 {
				teile = append(teile, bereichNamen[ber]+" "+x.String())
			}
		}
		was := "nichts"
		if len(teile) > 0 {
			was = strings.Join(teile, ", ")
		}
		fmt.Fprintf(&b, `<li><b>%s</b>: %s</li>`, esc(p.name), esc(was))
	}
	b.WriteString(`</ul></section>`)
	u := w.Tresor.Zugriffe()
	b.WriteString(`<section class=karte><h2>Protokoll</h2><p class=k>Jeder Zugriff eines Programms steht im Protokoll deines Tresors, auch die abgelehnten. Abgeschlossen kann es niemand lesen.</p>`)
	if len(u.Zaehler) == 0 {
		b.WriteString(`<p>Noch kein Zugriff in dieser Sitzung.</p>`)
	}
	b.WriteString(`<ul>`)
	for _, z := range u.Zaehler {
		zeile := fmt.Sprintf("%s: %s %s, %d erlaubt", programmName(z.Programm), bereichNamen[z.Bereich], z.Recht, z.Erlaubt)
		if z.Verweigert > 0 {
			zeile += fmt.Sprintf(", %d abgelehnt", z.Verweigert)
		}
		fmt.Fprintf(&b, `<li>%s</li>`, esc(zeile))
	}
	b.WriteString(`</ul>`)
	if len(u.Letzte) > 0 {
		b.WriteString(`<details><summary>Die letzten Zugriffe</summary><ul class=k>`)
		for _, z := range u.Letzte {
			if z.Bereich == "" {
				continue
			}
			zeile := fmt.Sprintf("%s · %s · %s %s · %s", uhrzeit(z.Am), programmName(z.Programm), bereichNamen[z.Bereich], z.Recht, z.Was)
			if z.Verweigert != "" {
				zeile += " · abgelehnt: " + z.Verweigert
			}
			fmt.Fprintf(&b, `<li>%s</li>`, esc(zeile))
		}
		b.WriteString(`</ul></details>`)
	}
	b.WriteString(`</section>`)
	seite(rw, http.StatusOK, "Freigaben", b.String(), "")
}

func programmName(id string) string {
	for _, p := range programme {
		if p.id == id {
			return p.name
		}
	}
	return id
}
