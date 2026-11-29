package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"maps"
	"slices"
	"strings"
	"time"
)

// Groups read by the box's model (archiv#42, owner 2026-11-11: „Gruppen
// durch das Modell einordnen“). While the vault is open, each round sends
// the active groups not yet named by the person and not yet read to the
// box's model, one after the other, the lease asked before each (as
// hinweise.go does): only the group's title and how many it has (owner
// 2026-11-29: „nur Gruppennamen und Mitgliederzahl“; no member's name, no
// message). The model answers one category of the group questions and
// how sure it is; a reading at modellSicher or more is the group's
// suggestion, the person's tap confirms it (the chip it marks). The
// reading is kept per group in the vault (umfeld/gruppen-modell.json), so
// no group is sent twice; nothing of a title or an answer is logged.

// gruppenLesung is what the model read of a group: its category ("" none
// readable), how sure, when.
type gruppenLesung struct {
	Kategorie string    `json:"k,omitempty"`
	Sicher    float64   `json:"s,omitempty"`
	Am        time.Time `json:"am"`
}

func gruppenModellLaden(innen Innen) map[string]gruppenLesung {
	out := map[string]gruppenLesung{}
	if b, err := innen.lesen(fachGruppenModell); err == nil {
		json.Unmarshal(b, &out)
	}
	return out
}

// modellKategorie is the category the model read of the group, if it is
// sure enough and says something (Sonstiges says nothing); n.mu is held.
func (n *Netz) modellKategorie(id string) string {
	if l, da := n.gruppenModell[id]; da && l.Sicher >= modellSicher && l.Kategorie != kategorieSonst {
		return l.Kategorie
	}
	return ""
}

// gruppenModellSetzen gives the net what the model read of the groups.
func (n *Netz) gruppenModellSetzen(gm map[string]gruppenLesung) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.gruppenModell = maps.Clone(gm)
}

// gruppenZuLesen are the active groups the person has not named (Später
// aside) and the model has not read, the newest first; n.mu is free.
func (n *Netz) gruppenZuLesen(gm map[string]gruppenLesung) (out []GruppenFrage) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, f := range n.gruppenFragen() {
		if _, da := gm[f.Gruppe.ID]; !da && nurZiffern.MatchString(f.Gruppe.ID) {
			out = append(out, *f.Gruppe)
		}
	}
	return out
}

// gruppenSystem is the model's instruction for a group: the same for every one.
func gruppenSystem() string {
	var ks []string
	for _, k := range kategorien {
		ks = append(ks, k+" ("+kategorieWorte[k]+")")
	}
	return `Du hilfst einer Person, ihre Gruppen-Chats einzuordnen. ` +
		`Du bekommst den Namen einer Gruppe und wie viele Mitglieder sie hat, sonst nichts. ` +
		`Sag, was für eine Gruppe das ist. Antworte nur mit JSON, genau in dieser Form: {"kategorie":"familie","sicher":0.8}. ` +
		`Erlaubte Kategorien: ` + strings.Join(ks, ", ") + `. „sicher“ ist eine Zahl von 0 bis 1. ` +
		`Ein Name allein ist kein Beweis („Team Oma“ kann die Familie sein); passt keine Kategorie, antworte {"kategorie":"sonstiges","sicher":0.5}.`
}

// gruppenFrage is the model's question about g: its title and its size, nothing else.
func (n *Netz) gruppenFrage(g GruppenFrage) string {
	return fmt.Sprintf("Gruppe: „%s“\nMitglieder: %d", g.Titel, max(n.gespraechGroesse(g.ID), len(g.Mitglieder)))
}

// gespraechGroesse is how many took part in the conversation id.
func (n *Netz) gespraechGroesse(id string) int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.gespraech[id].Groesse
}

// gruppenAntwortLesen reads the model's answer strictly: one JSON object
// with a known category and a sureness from 0 to 1, nothing after it; a
// fence around it is taken off. Unreadable: the zero reading.
func gruppenAntwortLesen(s string) gruppenLesung {
	s = strings.TrimSpace(s)
	if rest, ok := strings.CutPrefix(s, "```"); ok {
		rest = strings.TrimPrefix(rest, "json")
		s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rest), "```"))
	}
	var a struct {
		Kategorie string   `json:"kategorie"`
		Sicher    *float64 `json:"sicher"`
	}
	d := json.NewDecoder(strings.NewReader(s))
	if err := d.Decode(&a); err != nil {
		return gruppenLesung{}
	}
	if _, err := d.Token(); err != io.EOF {
		return gruppenLesung{}
	}
	k := strings.ToLower(strings.TrimSpace(a.Kategorie))
	if !slices.Contains(kategorien, k) || a.Sicher == nil || *a.Sicher < 0 || *a.Sicher > 1 {
		return gruppenLesung{}
	}
	return gruppenLesung{Kategorie: k, Sicher: *a.Sicher}
}

// gruppenRunde sends the groups to read to the model, one after the
// other, the lease asked before each; each reading is kept in the vault
// at once. The model taken or silent, or the vault closing: it stops,
// the rest waits. It logs counts, never a text or an answer.
func (u *Umfeld) gruppenRunde(ctx context.Context, innen Innen, n *Netz) {
	if !u.Modell.eingerichtet() || n == nil {
		return
	}
	gm := gruppenModellLaden(innen)
	n.gruppenModellSetzen(gm)
	gelesenJetzt, grund := 0, ""
	for _, g := range n.gruppenZuLesen(gm) {
		if ctx.Err() != nil {
			grund = "der Tresor schließt"
			break
		}
		modell, err := u.Modell.frei(ctx)
		if err != nil {
			grund = err.Error()
			break
		}
		antwort, err := u.Modell.fragen(ctx, modell, gruppenSystem(), n.gruppenFrage(g))
		if err != nil {
			grund = err.Error()
			break
		}
		l := gruppenAntwortLesen(antwort)
		l.Am = u.now()
		gm[g.ID] = l
		if err := innen.jsonSchreiben(fachGruppenModell, gm); err != nil {
			delete(gm, g.ID)
			grund = "speichern: " + err.Error()
			break
		}
		gelesenJetzt++
		n.gruppenModellSetzen(gm)
	}
	if grund != "" && ctx.Err() == nil {
		log.Printf("archiv: Umfeld: Gruppen warten auf eine spätere Runde: %s", grund)
	}
	if gelesenJetzt > 0 {
		u.geaendert()
		log.Printf("archiv: Umfeld: %d Gruppen vom Modell der Box eingeordnet", gelesenJetzt)
	}
}
