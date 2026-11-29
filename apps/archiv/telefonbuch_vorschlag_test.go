package main

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

// A chat's title as a phone-book group: no emojis, years, seasons or
// decorations; nothing when nothing that names a group is left.
func TestGruppenNameRegel(t *testing.T) {
	for _, c := range [][2]string{
		{"🌞 Kita Sonnenschein 2023/24 🌞", "Kita Sonnenschein"},
		{"Fußball E2 '19", "Fußball E2"},
		{"Fußball E2 ’19", "Fußball E2"},
		{"👨‍👩‍👧 Familie", "Familie"},
		{"2019", ""},
		{"🎉🎉", ""},
		{"A", ""},
		{"Abi 2005 – 2025", "Abi"},
		{"-- Skatrunde --", "Skatrunde"},
		{"Kita | | Eltern", "Kita | Eltern"},
		{"Yoga 🧘🏽‍♀️ Dienstag", "Yoga Dienstag"},
		{"🇩🇪 Urlaub 2024-25", "Urlaub"},
		{"Müller, Meier", ""}, // a comma splits CATEGORIES
		{"Firma", ""},
		{"<b>Chor</b>", ""},
		{"Chor\x07", ""}, // a control character: Homes refuses it, so no name
		{strings.Repeat("Lang ", 9), ""},
		{"Team 1:0", "Team 1:0"},
	} {
		if got := gruppenNameRegel(c[0]); got != c[1] {
			t.Errorf("%q → %q, want %q", c[0], got, c[1])
		}
	}
}

// The card reader reads what Homes reads for the phone book: N's given
// name and Zusatz, the groups (Firma aside) and the Über, by any of the
// three ways a phone writes it.
func TestKarteFuersTelefon(t *testing.T) {
	ks := kartenLesen("privat/", karteMit("t", "Thomas Müller", "N:Müller;Thomas;;;Kita\r\nCATEGORIES:Kita,Fußball\r\nRELATED;TYPE=x-referred-by;VALUE=text:Lena Berg\r\n")+
		karteMit("a", "Anna", "X-ANDROID-CUSTOM:vnd.android.cursor.item/relation;Paul Weber;11;;;;;;;;;;;;;\r\n")+
		karteMit("b", "Ben", "item1.X-ABRELATEDNAMES:Lena Berg\r\nitem1.X-ABLabel:referred by\r\n")+
		karteMit("c", "Carla", "RELATED;TYPE=x-referred-by:urn:uuid:123\r\nRELATED;TYPE=friend;VALUE=text:Lena Berg\r\n"))
	if len(ks) != 4 {
		t.Fatalf("%d cards", len(ks))
	}
	if k := ks[0]; k.vorname != "Thomas" || k.zusatz != "Kita" || k.family != "Müller" || !slices.Equal(k.kategorien, []string{"Kita", "Fußball"}) || k.ueber != "Lena Berg" {
		t.Fatalf("Thomas: %+v", k)
	}
	if ks[1].ueber != "Paul Weber" || ks[2].ueber != "Lena Berg" || ks[3].ueber != "" {
		t.Fatalf("the Über: %q %q %q", ks[1].ueber, ks[2].ueber, ks[3].ueber)
	}
}

// telefonbuchKarten are anna's phone's cards: UID, FN, the rest.
var telefonbuchKarten = [][3]string{
	{"ich", "Anna Berg", "N:Berg;Anna;;;\r\nTEL:0170 1111111\r\n"},
	{"t1", "Thomas Müller", "N:Müller;Thomas;;;\r\nORG:Werk AG\r\nTEL:0171 2222222\r\n"},
	{"t2", "Thomas Berg", "N:Berg;Thomas;;;\r\nCATEGORIES:Kita Sonnenschein\r\n"},
	{"l", "Lena Berg", "N:Berg;Lena;;;\r\nTEL:0172 3333333\r\n"},
	{"p", "Paul via Lena", ""},
	{"q", "Quentin via Lena", "RELATED;TYPE=x-referred-by;VALUE=text:Lena Berg\r\n"},
	{"o", "Opa Karl", ""},
	{"v", "Vera Versteckt", ""},
	{"k1", "Klaus Klasse", ""},
	{"k2", "Kurt Klasse", ""},
}

// telefonbuchNetz is anna's phone with a household card, a group of
// seven (Kita), a group of fifty (a class), one with her alone among her
// contacts, two Thomas, a „via“ card, and her own, a deceased's and a
// hidden card.
func telefonbuchNetz() (netzTabelle, []buchKarte) {
	t0 := time.Date(2021, 4, 3, 10, 0, 0, 0, time.UTC)
	ks := kartenLesen("haushalt/", karteMit("h1", "Hanna Haus", ""))
	for _, k := range telefonbuchKarten {
		ks = append(ks, kartenLesen("privat/", karteMit(k[0], k[1], k[2]))...)
	}
	var kontakte []netzKontakt
	for _, k := range ks {
		kontakte = append(kontakte, netzKontakt{Key: k.key, Name: k.name})
	}
	gross := []string{"privat/k1", "privat/k2", "privat/ich"}
	return netzTabelle{Namen: map[string]string{}, Ich: "privat/ich", Kontakte: kontakte,
		Gespraeche: []netzGespraech{
			{ID: "1", Art: gespraechChat, Titel: "🌞 Kita Sonnenschein 2023/24 🌞", Groesse: 7, Erste: t0, Zuletzt: t0.AddDate(5, 6, 0),
				Wer: []string{"privat/ich", "privat/t2", "privat/l", "privat/p", "haushalt/h1", "privat/o", "privat/v"}},
			{ID: "2", Art: gespraechChat, Titel: "Fußball E2 '19", Groesse: 5, Erste: t0.AddDate(-1, 0, 0), Zuletzt: t0,
				Wer: []string{"privat/ich", "privat/t1", "privat/l"}},
			{ID: "3", Art: gespraechChat, Titel: "Nur ich", Groesse: 4, Wer: []string{"privat/ich"}},
			{ID: "4", Art: gespraechMail, Groesse: 3, Wer: []string{"privat/ich", "privat/t1", "privat/l"}},
		},
		Grosse: []netzGespraech{{ID: "5", Art: gespraechChat, Titel: "Klasse 3b", Groesse: 50, Wer: gross}},
	}, ks
}

func gruppenZeilen(t telefonVorschlaege) (out []string) {
	for _, g := range t.Gruppen {
		var wer []string
		for _, m := range g.Mitglieder {
			wer = append(wer, m.Zeile.Name)
		}
		out = append(out, fmt.Sprintf("%s(%s)=%s", g.Name, g.Quelle, strings.Join(wer, ",")))
	}
	return out
}

// Only the person's own phone contacts are suggested: never a household
// card, her own, a deceased's or a hidden one's, never a group already on
// the card; a group needs two of her contacts; a big one (fifty) counts
// for the phone book. Her own word for a group goes before its title. The
// last active group comes first (owner 2026-11-29), one without a known
// message last.
func TestTelefonbuchVorschlaege(t *testing.T) {
	tab, ks := telefonbuchNetz()
	n := neuesNetz(tab, map[string]string{"privat/v": verbergenAus}, nil, time.UTC, nil)
	n.verstorben = map[string]time.Time{"privat/o": time.Now()}
	n.totMarken()
	got := telefonbuchVorschlaege(ks, n.telefonbuchSicht())
	if g := gruppenZeilen(got); !slices.Equal(g, []string{"Kita Sonnenschein(regel)=Lena Berg,Paul via Lena", "Fußball E2(regel)=Lena Berg,Thomas Müller", "Klasse 3b(regel)=Klaus Klasse,Kurt Klasse", "Nur ich(regel)="}) {
		t.Fatalf("groups: %q", g)
	}
	if !got.Gruppen[0].Zuletzt.Equal(time.Date(2026, 10, 3, 10, 0, 0, 0, time.UTC)) || !got.Gruppen[2].Zuletzt.IsZero() {
		t.Fatalf("the last message: %v %v", got.Gruppen[0].Zuletzt, got.Gruppen[2].Zuletzt)
	}
	z := got.Gruppen[0].Mitglieder[0]
	if z.Zeile != (telefonZeile{UID: "l", Name: "Lena Berg", Art: telGruppe, Vorher: "", Nachher: "Kita Sonnenschein"}) || !strings.Contains(z.Weil, "„🌞 Kita Sonnenschein 2023/24 🌞“") {
		t.Fatalf("a line: %+v", z)
	}
	if len(got.Ueber) != 1 || got.Ueber[0].Zeile != (telefonZeile{UID: "p", Name: "Paul via Lena", Art: telUeber, Nachher: "Lena Berg"}) {
		t.Fatalf("Über: %+v", got.Ueber)
	}
	// two Thomas: the one in the Kita by his card's group, the other by the chat only he is in
	if len(got.Zusatz) != 1 || got.Zusatz[0].Vorname != "Thomas" || len(got.Zusatz[0].Zeilen) != 2 {
		t.Fatalf("Zusatz: %+v", got.Zusatz)
	}
	b, m := got.Zusatz[0].Zeilen[0], got.Zusatz[0].Zeilen[1]
	if b.Zeile.Name != "Thomas Berg" || b.Zeile.Nachher != "Kita Sonnenschein" || m.Zeile.Nachher != "Fußball E2" || !strings.Contains(m.Weil, "seit eurer ersten Nachricht in „Fußball E2 '19“ (4.2020)") {
		t.Fatalf("Zusatz: %+v %+v", b, m)
	}
	if got.Gruppen[3].Info != "4 Mitglieder · keiner davon in deinen Kontakten erkannt" || got.Gruppen[0].Info != "" {
		t.Fatalf("the group only shown: %+v", got.Gruppen[3])
	}
	if got.Zahl() != 5 {
		t.Fatalf("Zahl %d", got.Zahl())
	}

	n.gruppen = map[string]gruppenAntwort{"1": {Kategorie: kategorieEigen, Name: "Kita"}, "2": {Kategorie: "verein"}}
	if g := gruppenZeilen(telefonbuchVorschlaege(ks, n.telefonbuchSicht())); g[0] != "Kita(eigen)=Lena Berg,Paul via Lena,Thomas Berg" {
		t.Fatalf("her own word: %q", g)
	}

	// a Lena more: „via Lena“ names nobody for sure
	ks2 := append(slices.Clone(ks), kartenLesen("privat/", karteMit("l2", "Lena Wolf", "N:Wolf;Lena;;;\r\n"))...)
	if u := ueberVorschlaege(ks2, nil); len(u) != 0 {
		t.Fatalf("two Lenas: %+v", u)
	}
	// a Thomas who has a Zusatz already keeps it; one with the same group gets none
	ks3 := append(slices.Clone(ks), kartenLesen("privat/", karteMit("t3", "Thomas Wolf", "N:Wolf;Thomas;;;Fußball E2\r\n"))...)
	for _, v := range telefonbuchVorschlaege(ks3, n.telefonbuchSicht()).Zusatz {
		for _, z := range v.Zeilen {
			if z.Zeile.UID == "t3" || z.Zeile.Nachher == "Fußball E2" {
				t.Fatalf("a taken Zusatz again: %+v", z)
			}
		}
	}
}

// No group is left out silently (owner 2026-11-29, „Abschluss 1995“): too
// big, none or one of her contacts recognised, all of them in it already
// — each is a row that says why, ticked only for a member to take, its
// members in its details, found by the search; only a group with a member
// to take counts.
func TestTelefonbuchGruppenNichtWeg(t *testing.T) {
	var ks []buchKarte
	for _, k := range [][3]string{{"a", "Anna Alt", "CATEGORIES:Kegeln\r\n"}, {"b", "Bert Alt", "CATEGORIES:Kegeln\r\n"}, {"c", "Carl Neu", ""}} {
		ks = append(ks, kartenLesen("privat/", karteMit(k[0], k[1], k[2]))...)
	}
	s := telefonbuchSicht{eigen: map[string]string{}, nie: map[string]bool{}, gruppen: []netzGespraech{
		{ID: "1", Art: gespraechChat, Titel: "Stadtteil", Groesse: 412},
		{ID: "2", Art: gespraechChat, Titel: "Abschluss 1995", Groesse: 143, OhneNummer: 140},
		{ID: "3", Art: gespraechChat, Titel: "Chor", Groesse: 20},
		{ID: "4", Art: gespraechChat, Titel: "Yoga", Groesse: 9, Wer: []string{"privat/c"}},
		{ID: "5", Art: gespraechChat, Titel: "Kegeln", Groesse: 8, Wer: []string{"privat/a", "privat/b"}},
	}}
	got := telefonbuchVorschlaege(ks, s)
	info := map[string]string{}
	for _, g := range got.Gruppen {
		info[g.Name] = g.Info
	}
	want := map[string]string{"Stadtteil": "zu groß (412 Mitglieder)", "Abschluss": "143 Mitglieder · keiner erkannt – WhatsApp zeigt die Nummern nicht",
		"Chor": "20 Mitglieder · keiner davon in deinen Kontakten erkannt", "Yoga": "9 Mitglieder · 1 davon in deinen Kontakten erkannt",
		"Kegeln": "8 Mitglieder · 2 davon in deinen Kontakten erkannt · alle schon in der Gruppe"}
	if !maps.Equal(info, want) || got.Zahl() != 1 {
		t.Fatalf("the groups: %q, Zahl %d", info, got.Zahl())
	}
	var b strings.Builder
	telGruppenAbschnitt(&b, got.Gruppen, nil, "bert", time.Time{})
	page := b.String()
	for _, w := range []string{`value="kegeln" aria-label="Kegeln auswählen" disabled>`, `value="yoga" aria-label="Yoga auswählen">`, `<span class="chip treffer" data-wer="Bert Alt">Bert Alt</span>`,
		`>Carl Neu</label>`, "alle schon in der Gruppe"} {
		if !strings.Contains(page, esc(w)) && !strings.Contains(page, w) {
			t.Fatalf("%q missing:\n%s", w, page)
		}
	}
	if strings.Count(page, " hidden><input type=checkbox name=gruppe") != 4 { // the search for Bert shows Kegeln only
		t.Fatalf("the search:\n%s", page)
	}
	if o := got.ohne(map[string]telEntscheid{got.Gruppen[0].Mitglieder[0].id(): {Was: "nein"}}); len(o.Gruppen) != 4 {
		t.Fatalf("a group only shown went, or the one decided stayed: %+v", o.Gruppen)
	}
}
