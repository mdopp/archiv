package main

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// Fürs Telefonbuch (owner 2026-11-29): suggestions for the person's own
// phone contacts (handy-kontakte, never the household's, never a card
// deleted on the phone, never her own, a deceased's or a hidden one's):
//
//   - a group: the cleaned name of a WhatsApp, Signal or MMS group of up
//     to telefonbuchMax members, for each of her own contacts in it whose
//     card lacks it; a group with fewer than two of them, a bigger one or
//     one all of them carry already is shown with why (Info);
//   - Kennengelernt über: a card named „Paul via Lena“ whose Lena is one
//     of her own contacts, when the card names nobody yet;
//   - a Zusatz for two (or more) of one first name („Thomas (Kita)“): a
//     group only one of them is in (the earliest shared first, from its
//     first message), else „über <Vorname>“ of its Über, else its company.
//
// Each suggestion is one line as Homes takes it (telefonZeile: the card's
// UID and name, the kind, before and after) with its reason, which stays
// in the vault. Nothing here writes or sends: the tab does, at her tap.

// The kinds of a line, as Homes and the phone read them (homes
// kontaktantwort ArtGruppe, ArtUeber, ArtZusatz).
const (
	telGruppe = "gruppe"
	telUeber  = "ueber"
	telZusatz = "zusatz"
)

// Where a group's name comes from.
const (
	quelleEigen  = "eigen"  // the person's own word for the group (the Gruppen tab)
	quelleModell = "modell" // the box's model cleaned the title (gruppennamen.go)
	quelleRegel  = "regel"  // the title without emojis and years
)

const zusatzMax = 40 // homes kontaktantwort.GrenzeZusatz

// telefonZeile is one line for Homes: the card's UID and name as the
// archive read it, the kind, and the value before and after.
type telefonZeile struct {
	UID     string `json:"uid"`
	Name    string `json:"name"`
	Art     string `json:"art"`
	Vorher  string `json:"vorher"`
	Nachher string `json:"nachher"`
}

// telVorschlag is a line with its reason (for the page, never for Homes).
type telVorschlag struct {
	Zeile telefonZeile
	Weil  string
}

// telGruppenVorschlag is one group with the members whose cards lack it,
// its chats' last message (zero: none known), its size, the names of her
// contacts in it and, for a group only shown, why (telInfo).
type telGruppenVorschlag struct {
	Name, Titel, Quelle, Info string
	Zuletzt                   time.Time
	Groesse                   int
	Mitglieder                []telVorschlag
	Erkannt                   []string
	ohneNummer                bool
}

// telVettern are contacts of one first name, with the Zusatz suggested for each.
type telVettern struct {
	Vorname string
	Zeilen  []telVorschlag
}

type telefonVorschlaege struct {
	Gruppen []telGruppenVorschlag
	Ueber   []telVorschlag
	Zusatz  []telVettern
}

// Zahl is how many suggestions there are: a group with a member to take, an Über, a first name each.
func (t telefonVorschlaege) Zahl() int {
	n := len(t.Ueber) + len(t.Zusatz)
	for _, g := range t.Gruppen {
		n += min(1, len(g.Mitglieder))
	}
	return n
}

// telefonbuchSicht is what „Fürs Telefonbuch“ reads of the net.
type telefonbuchSicht struct {
	gruppen []netzGespraech   // the titled group chats, the big ones too
	eigen   map[string]string // conversation id → her own word for the group
	modell  map[string]string // conversation id → the model's name for its title (gruppennamen.go)
	// ereignisse: who sent her which card, who added whom (ereignisse.go), the oldest first
	ereignisse []kennEreignis
	nie        map[string]bool // card keys never suggested: hers, a deceased's, a hidden one's
}

// telefonbuchSicht is the net's part for the suggestions.
func (n *Netz) telefonbuchSicht() telefonbuchSicht {
	n.mu.Lock()
	defer n.mu.Unlock()
	s := telefonbuchSicht{eigen: map[string]string{}, nie: map[string]bool{}}
	for _, g := range slices.Concat(n.st.Gespraeche, n.st.Grosse) {
		if g.Art == gespraechChat && g.Groesse >= gruppeMin && strings.TrimSpace(g.Titel) != "" {
			s.gruppen = append(s.gruppen, g)
		}
	}
	for id, a := range n.gruppen {
		if a.Kategorie == kategorieEigen && gruppeForm(a.Name) {
			s.eigen[id] = a.Name
		}
	}
	for _, k := range n.st.Kontakte {
		id := n.von[k.Key]
		if v := n.verborgen[id]; id == "" || n.selbst[id] || n.knoten[id].Tot || v == verbergenAus || v == verbergenNicht {
			s.nie[k.Key] = true
		}
	}
	return s
}

// gruppenName is the name a group is suggested under, and where it comes
// from: her own word, else the model's („“ when it said the title names
// nothing), else the rule's; "" none.
func (s telefonbuchSicht) gruppenName(g netzGespraech) (string, string) {
	if e := s.eigen[g.ID]; e != "" {
		return e, quelleEigen
	}
	if m, da := s.modell[g.ID]; da {
		return m, map[bool]string{true: quelleModell}[m != ""]
	}
	if r := gruppenNameRegel(g.Titel); r != "" {
		return r, quelleRegel
	}
	return "", ""
}

// telefonbuchVorschlaege are the suggestions for the person's own phone
// cards among ks (the round's cards, privat/ for her phone).
func telefonbuchVorschlaege(ks []buchKarte, s telefonbuchSicht) telefonVorschlaege {
	eigene := map[string]buchKarte{}
	var reihe []buchKarte
	for _, k := range ks {
		if strings.HasPrefix(k.key, "privat/") && !s.nie[k.key] {
			eigene[k.key] = k
			reihe = append(reihe, k)
		}
	}
	t := telefonVorschlaege{Gruppen: gruppenVorschlaege(eigene, s)}
	t.Ueber = ueberVorschlaege(reihe, s.ereignisse)
	t.Zusatz = zusatzVorschlaege(reihe, s, t.Ueber)
	return t
}

func uidVon(key string) string { _, uid, _ := strings.Cut(key, "/"); return uid }

// ohneZeit orders a conversation without a first message after the others.
func ohneZeit(t time.Time) int {
	if t.IsZero() {
		return 1
	}
	return 0
}

// inGruppe: the card is in the group g already (as Homes compares: case aside).
func (k buchKarte) inGruppe(g string) bool {
	return slices.ContainsFunc(k.kategorien, func(c string) bool { return strings.EqualFold(c, g) })
}

// gruppenVorschlaege: each group by its name (two chats of one name are
// one group), its members without it, the last active first (owner
// 2026-11-29: „viele Gruppen waren wirklich alt“); none left out (telInfo).
func gruppenVorschlaege(eigene map[string]buchKarte, s telefonbuchSicht) []telGruppenVorschlag {
	var out []telGruppenVorschlag
	wo := map[string]int{}
	for _, g := range s.gruppen {
		var dabei []buchKarte
		for _, key := range g.Wer {
			if k, da := eigene[key]; da && !slices.ContainsFunc(dabei, func(d buchKarte) bool { return d.key == key }) {
				dabei = append(dabei, k)
			}
		}
		name, quelle := s.gruppenName(g)
		if name == "" {
			continue
		}
		i, da := wo[klar(name)]
		if !da {
			i, wo[klar(name)] = len(out), len(out)
			out = append(out, telGruppenVorschlag{Name: name, Titel: g.Titel, Quelle: quelle})
		}
		if g.Zuletzt.After(out[i].Zuletzt) {
			out[i].Zuletzt = g.Zuletzt
		}
		out[i].Groesse, out[i].ohneNummer = max(out[i].Groesse, g.Groesse), out[i].ohneNummer || g.OhneNummer > 0
		for _, k := range dabei {
			uid := uidVon(k.key)
			if !slices.Contains(out[i].Erkannt, k.name) {
				out[i].Erkannt = append(out[i].Erkannt, k.name)
			}
			if k.inGruppe(name) || slices.ContainsFunc(out[i].Mitglieder, func(v telVorschlag) bool { return v.Zeile.UID == uid }) {
				continue
			}
			out[i].Mitglieder = append(out[i].Mitglieder, telVorschlag{Zeile: telefonZeile{UID: uid, Name: k.name, Art: telGruppe, Nachher: name},
				Weil: "in der Gruppe „" + g.Titel + "“"})
		}
	}
	for i, g := range out {
		slices.SortFunc(g.Mitglieder, func(a, b telVorschlag) int { return strings.Compare(a.Zeile.Name, b.Zeile.Name) })
		slices.Sort(g.Erkannt)
		out[i].Info = telInfo(g)
	}
	slices.SortFunc(out, func(a, b telGruppenVorschlag) int {
		return cmp.Or(b.Zuletzt.Compare(a.Zuletzt), len(b.Mitglieder)-len(a.Mitglieder), strings.Compare(klar(a.Name), klar(b.Name)))
	})
	return out
}

// telInfo is why a group is only shown, or what makes it a group of one
// (owner 2026-11-29, „große Gruppen nicht still weglassen“): too big to
// read, none or one of her contacts recognised, all of them in it
// already; "" a plain suggestion.
func telInfo(g telGruppenVorschlag) string {
	n, mitglieder := len(g.Erkannt), anzahl(g.Groesse, "Mitglied", "Mitglieder")+" · "
	erkannt := fmt.Sprintf("%d davon in deinen Kontakten erkannt", n)
	switch {
	case n == 0 && g.Groesse > telefonbuchMax:
		return "zu groß (" + anzahl(g.Groesse, "Mitglied", "Mitglieder") + ")"
	case n == 0 && g.ohneNummer:
		return mitglieder + "keiner erkannt – WhatsApp zeigt die Nummern nicht"
	case n == 0:
		return mitglieder + "keiner davon in deinen Kontakten erkannt"
	case len(g.Mitglieder) == 0:
		return mitglieder + erkannt + " · alle schon in der Gruppe"
	case n == 1:
		return mitglieder + erkannt
	}
	return ""
}

// eineVon is the one card among ks named wer (its whole name, else its
// first name when wer is one word), never ohne; false when none or several.
func eineVon(ks []buchKarte, wer, ohne string) (buchKarte, bool) {
	var treffer []buchKarte
	for _, k := range ks {
		ganz := klar(k.name) == klar(wer)
		vorn := !strings.Contains(wer, " ") && klar(vornameVon(k)) == klar(wer)
		if k.key != ohne && (ganz || vorn) {
			treffer = append(treffer, k)
		}
	}
	if len(treffer) != 1 {
		return buchKarte{}, false
	}
	// Homes finds the Über by the name it gets: no other card may carry it
	gleich := slices.ContainsFunc(ks, func(k buchKarte) bool { return k.key != treffer[0].key && klar(k.name) == klar(treffer[0].name) })
	return treffer[0], !gleich
}

// ueberVorschlaege: a card named „Paul via Lena“ (namensmuster's „über“
// words) with no Über yet is known through Lena, when Lena is exactly one
// of her own contacts; else, the first time Lena sent her Paul's card or
// added Paul to a group (es), by their numbers.
func ueberVorschlaege(ks []buchKarte, es []kennEreignis) (out []telVorschlag) {
	for _, k := range ks {
		m, ok := woerter.imMuster(k.name)
		if k.ueber != "" || !ok || !m.Ueber || len(m.Ziele) != 1 {
			continue
		}
		if z, ok := eineVon(ks, m.Ziele[0], k.key); ok {
			out = append(out, telVorschlag{Zeile: telefonZeile{UID: uidVon(k.key), Name: k.name, Art: telUeber, Nachher: z.name},
				Weil: "„" + k.name + "“ in deinem Telefonbuch"})
		}
	}
	for _, e := range es {
		von, ok := karteMitNummer(ks, e.Von)
		for _, n := range e.Wen {
			k, da := karteMitNummer(ks, n)
			if !ok || !da || k.key == von.key || k.ueber != "" || slices.ContainsFunc(out, func(v telVorschlag) bool { return v.Zeile.UID == uidVon(k.key) }) {
				continue
			}
			if z, eins := eineVon(ks, von.name, k.key); eins && z.key == von.key {
				weil := von.name + " hat dir am " + e.Am.Format("2.1.2006") + " diesen Kontakt geschickt"
				if e.Art == ereignisDazu {
					weil = von.name + " hat " + k.name + " am " + e.Am.Format("2.1.2006") + " zur Gruppe „" + e.Gruppe + "“ hinzugefügt"
				}
				out = append(out, telVorschlag{Zeile: telefonZeile{UID: uidVon(k.key), Name: k.name, Art: telUeber, Nachher: von.name}, Weil: weil})
			}
		}
	}
	slices.SortFunc(out, func(a, b telVorschlag) int { return strings.Compare(a.Zeile.Name, b.Zeile.Name) })
	return out
}

// karteMitNummer is the one card of ks with the number n (last nine
// digits; cards of one name count as one); false when none or several.
func karteMitNummer(ks []buchKarte, n string) (buchKarte, bool) {
	keys := teilnehmerKarten(gespraechsTeilnehmer{Telefon: n}, ks)
	i := slices.IndexFunc(ks, func(k buchKarte) bool { return len(keys) > 0 && k.key == keys[0] })
	if i < 0 {
		return buchKarte{}, false
	}
	return ks[i], true
}

// vornameVon is a card's first name: N's given name, else its name's first word.
func vornameVon(k buchKarte) string {
	if k.vorname != "" {
		return k.vorname
	}
	return strings.Fields(k.name + " ")[0]
}

// zusatzForm: z can be a Zusatz (homes kontaktantwort.Zusatzform) that
// says more than k's own names.
func zusatzForm(z string, k buchKarte) bool {
	return eineZeile(z) && len([]rune(z)) <= zusatzMax && klar(z) != klar(k.family) && klar(z) != klar(vornameVon(k))
}

// zusatzVorschlaege: for each first name two or more of her own contacts
// carry, a Zusatz for each card without one, distinct from the others'.
func zusatzVorschlaege(ks []buchKarte, s telefonbuchSicht, ueber []telVorschlag) []telVettern {
	je := map[string][]buchKarte{}
	for _, k := range ks {
		if v := klar(vornameVon(k)); v != "" {
			je[v] = append(je[v], k)
		}
	}
	vorgeschlagen := map[string]string{}
	for _, u := range ueber {
		vorgeschlagen[u.Zeile.UID] = u.Zeile.Nachher
	}
	var out []telVettern
	for _, v := range slices.Sorted(maps.Keys(je)) {
		gs := je[v]
		if len(gs) < 2 {
			continue
		}
		var zeilen []telVorschlag
		vergeben := map[string]int{}
		for _, k := range gs {
			vergeben[klar(k.zusatz)]++
		}
		for _, k := range gs {
			if k.zusatz != "" {
				continue
			}
			z, weil := zusatzFuer(k, gs, s, cmp.Or(k.ueber, vorgeschlagen[uidVon(k.key)]))
			if z != "" {
				vergeben[klar(z)]++
				zeilen = append(zeilen, telVorschlag{Zeile: telefonZeile{UID: uidVon(k.key), Name: k.name, Art: telZusatz, Nachher: z}, Weil: weil})
			}
		}
		zeilen = slices.DeleteFunc(zeilen, func(z telVorschlag) bool { return vergeben[klar(z.Zeile.Nachher)] > 1 })
		if len(zeilen) > 0 {
			slices.SortFunc(zeilen, func(a, b telVorschlag) int { return strings.Compare(a.Zeile.Name, b.Zeile.Name) })
			out = append(out, telVettern{Vorname: vornameVon(gs[0]), Zeilen: zeilen})
		}
	}
	return out
}

// zusatzFuer is the Zusatz that tells k from the others of its first name
// (gs) and why: a group of its card none of them has, else a group chat
// only k is in among them (the earliest first), else „über <Vorname>“ of
// its Über, else its company; "" none.
func zusatzFuer(k buchKarte, gs []buchKarte, s telefonbuchSicht, ueber string) (string, string) {
	andere := slices.DeleteFunc(slices.Clone(gs), func(o buchKarte) bool { return o.key == k.key })
	for _, c := range k.kategorien {
		if zusatzForm(c, k) && !slices.ContainsFunc(andere, func(o buchKarte) bool { return o.inGruppe(c) }) {
			return c, "die Gruppe „" + c + "“ auf der Karte"
		}
	}
	chats := slices.Clone(s.gruppen)
	slices.SortStableFunc(chats, func(a, b netzGespraech) int {
		return cmp.Or(cmp.Compare(ohneZeit(a.Erste), ohneZeit(b.Erste)), a.Erste.Compare(b.Erste))
	})
	for _, g := range chats {
		name, _ := s.gruppenName(g)
		nur := slices.Contains(g.Wer, k.key) && !slices.ContainsFunc(andere, func(o buchKarte) bool { return slices.Contains(g.Wer, o.key) })
		if nur && zusatzForm(name, k) {
			if g.Erste.IsZero() {
				return name, "aus der Gruppe „" + g.Titel + "“"
			}
			return name, "seit eurer ersten Nachricht in „" + g.Titel + "“ (" + g.Erste.Format("1.2006") + ")"
		}
	}
	if ws := strings.Fields(ueber); len(ws) > 0 && zusatzForm("über "+ws[0], k) {
		return "über " + ws[0], "kennengelernt über " + ueber
	}
	if o := k.firma; zusatzForm(o, k) && !firmenPlatzhalter[klar(o)] {
		return o, "die Firma auf der Karte"
	}
	return "", ""
}
