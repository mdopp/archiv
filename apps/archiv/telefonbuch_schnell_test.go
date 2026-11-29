package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// telJSON is anna asking as the tab's script does.
var telJSON = map[string]string{proxyHeader: anna[proxyHeader], "Remote-User": anna["Remote-User"], "Accept": "application/json"}

var telGruppenIDs = []string{idVon(telGruppe, "l", "Kita Sonnenschein"), idVon(telGruppe, "p", "Kita Sonnenschein"),
	idVon(telGruppe, "l", "Fußball E2"), idVon(telGruppe, "t1", "Fußball E2"), idVon(telGruppe, "k1", "Klasse 3b"), idVon(telGruppe, "k2", "Klasse 3b")}

// telAlleGruppen is Übernehmen with every group ticked, their members as they come.
func telAlleGruppen(*webTest) url.Values {
	return url.Values{"tu": {"nehmen"}, "gruppe": {"kitasonnenschein", "fussballe2", "klasse3b"}, "id": telGruppenIDs}
}

// telJSONPost is a tap as the tab's script sends it, its answer read.
func telJSONPost(t *testing.T, wt *webTest, form url.Values) telAntwort {
	t.Helper()
	rec := wt.rufe("POST", telefonbuchPfad, telJSON, form)
	var a telAntwort
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") || json.Unmarshal(rec.Body.Bytes(), &a) != nil {
		t.Fatalf("the script's tap: %d %s", rec.Code, rec.Body)
	}
	return a
}

// telReihe is the row of the group named (klar) such, as the page has it.
func telReihe(t *testing.T, page, such string) string {
	t.Helper()
	m := regexp.MustCompile(`<li class=tb-reihe data-reihe data-such="` + such + `[^"]*"[^>]*>.*?</details></li>`).FindString(page)
	if m == "" {
		t.Fatalf("no row %q:\n%s", such, page)
	}
	return m
}

// The groups by their last message (owner 2026-11-29: „viele Gruppen
// waren wirklich alt“): each says when it was last active, those quiet
// for 24 months (or with no message known) wait folded under „Ältere
// Gruppen“ at the end; the members are in each group's details only.
func TestTelefonbuchAlt(t *testing.T) {
	wt, _ := telBox(t, nil)
	page := wt.rufe("GET", telefonbuchTabPfad, anna, nil).Body.String()
	kita, alt, fussball, klasse := strings.Index(page, `data-such="kitasonnenschein`), strings.Index(page, `<details id=tb-alt><summary>Ältere Gruppen (3)</summary>`),
		strings.Index(page, `data-such="fussballe2`), strings.Index(page, `data-such="klasse3b`)
	if kita < 0 || alt < kita || fussball < alt || klasse < fussball {
		t.Fatalf("the order: Kita %d, Ältere %d, Fußball %d, Klasse %d:\n%s", kita, alt, fussball, klasse, page)
	}
	if !strings.Contains(page, "2 deiner Kontakte · zuletzt aktiv: April 2021") || strings.Contains(telReihe(t, page, "klasse3b"), "zuletzt aktiv") {
		t.Fatalf("last active:\n%s", page)
	}
	for _, such := range []string{"kitasonnenschein", "fussballe2", "klasse3b"} {
		r := telReihe(t, page, such)
		summary, details, _ := strings.Cut(r, "</summary>")
		if !strings.Contains(r, "<details><summary>") || strings.Contains(summary, "chip") || strings.Count(details, `<label class="chip"`) != 2 {
			t.Fatalf("the members not only in the details: %s", r)
		}
	}
}

// One search over group and member names: the page filters by it as a
// GET (?q=, the script does the same as she types). A person found shows
// her groups with her named and marked, and opens „Ältere Gruppen“ when
// one is there; a group's name finds the group; nothing found says so.
func TestTelefonbuchSuche(t *testing.T) {
	wt, _ := telBox(t, nil)
	sieht := func(page, such string) bool {
		m := regexp.MustCompile(`data-such="` + such + `[^"]*"( hidden)?>`).FindStringSubmatch(page)
		if m == nil {
			t.Fatalf("no row %q", such)
		}
		return m[1] == ""
	}
	page := wt.rufe("GET", telefonbuchTabPfad+"&q=lena", anna, nil).Body.String()
	if !sieht(page, "kitasonnenschein") || !sieht(page, "fussballe2") || sieht(page, "klasse3b") || !sieht(page, "paulvialena") || sieht(page, "thomas") {
		t.Fatalf("q=lena:\n%s", page)
	}
	if r := telReihe(t, page, "kitasonnenschein"); !strings.Contains(r, `<span class="k tb-mit">mit <mark>Lena Berg</mark>, <mark>Paul via Lena</mark></span>`) || !strings.Contains(r, `<label class="chip treffer" data-wer="Lena Berg">`) || strings.Contains(telReihe(t, page, "fussballe2"), "<mark>Thomas") {
		t.Fatalf("Lena not named: %s", r)
	}
	if !strings.Contains(page, `<details id=tb-alt open>`) || !strings.Contains(page, `value="lena"`) || !strings.Contains(page, `id=tb-nichts hidden`) {
		t.Fatalf("q=lena, the old groups and the field:\n%s", page)
	}
	page = wt.rufe("GET", telefonbuchTabPfad+"&q=Kita+sonnen", anna, nil).Body.String()
	if !sieht(page, "kitasonnenschein") || sieht(page, "fussballe2") || strings.Contains(telReihe(t, page, "kitasonnenschein"), "<mark>") || strings.Contains(page, "tb-alt open") {
		t.Fatalf("q=Kita sonnen:\n%s", page)
	}
	page = wt.rufe("GET", telefonbuchTabPfad+"&q=M%C3%BCller", anna, nil).Body.String()
	if !sieht(page, "fussballe2") || sieht(page, "kitasonnenschein") || !sieht(page, "thomas") {
		t.Fatalf("q=Müller:\n%s", page)
	}
	page = wt.rufe("GET", telefonbuchTabPfad+"&q=niemand", anna, nil).Body.String()
	if strings.Contains(page, `id=tb-nichts hidden`) || !strings.Contains(page, esc(saysTelefonbuchNichtGefunden)) {
		t.Fatalf("nothing found:\n%s", page)
	}
	if page = wt.rufe("GET", telefonbuchTabPfad, anna, nil).Body.String(); regexp.MustCompile(`data-such="[^"]*" hidden>`).MatchString(page) || strings.Contains(page, "<mark>") {
		t.Fatalf("no search hides a row:\n%s", page)
	}
	// a tap without script comes back to the same search
	rec := wt.rufe("POST", telefonbuchPfad, anna, url.Values{"tu": {"nehmen"}, "q": {"lena"}, "id": {idVon(telUeber, "p", "Lena Berg")}})
	if l := rec.Header().Get("Location"); !strings.Contains(l, "q=lena") {
		t.Fatalf("the search is lost: %s", l)
	}
}

// Übernehmen sends every tick in one packet, exactly the ticked lines:
// the ticked groups' ticked members, the ticked Über and Zusatz, nothing
// of a group not ticked; the answer names each line's end for its row,
// and the bar's sentence. A row's Rückgängig sends its lines back.
func TestTelefonbuchEinPaket(t *testing.T) {
	wt, homes := telBox(t, nil)
	zusatz := idVon(telZusatz, "t1", "Fußball E2")
	form := url.Values{"tu": {"nehmen"}, "gruppe": {"kitasonnenschein", "fussballe2"}, "id": append(slices.Clone(telGruppenIDs), idVon(telUeber, "p", "Lena Berg"), zusatz)}
	a := telJSONPost(t, wt, form)
	ps := homes.genommen()
	if len(ps) != 1 {
		t.Fatalf("%d packets", len(ps))
	}
	var got []string
	for _, z := range ps[0].Zeilen {
		got = append(got, z.Art+"|"+z.UID+"|"+klar(z.Nachher))
	}
	want := append(slices.Clone(telGruppenIDs[:4]), idVon(telUeber, "p", "Lena Berg"), zusatz)
	if slices.Sort(got); !slices.Equal(got, slices.Sorted(slices.Values(want))) {
		t.Fatalf("the packet's lines: %q", got)
	}
	if a.Meldung != "6 übernommen · dein Telefon trägt es ein" || a.Fehler || len(a.Zeilen) != 6 {
		t.Fatalf("the answer: %+v", a)
	}
	for _, id := range want {
		if a.Zeilen[id] != (telZeilenStand{Was: telGenommen, Text: "übernommen"}) {
			t.Fatalf("%s: %+v", id, a.Zeilen[id])
		}
	}

	// Rückgängig on the Kita's row: its two lines go back in one packet, open again
	a = telJSONPost(t, wt, url.Values{"tu": {"zurueck"}, "id": telGruppenIDs[:2]})
	ps = homes.genommen()
	if len(ps) != 2 || len(ps[1].Zeilen) != 2 || ps[1].Zeilen[0].Vorher != "Kita Sonnenschein" || ps[1].Zeilen[0].Nachher != "" {
		t.Fatalf("Rückgängig: %+v", ps)
	}
	if a.Meldung != saysTelefonbuchZurueck || a.Zeilen[telGruppenIDs[0]].Was != "offen" || a.Zeilen[telGruppenIDs[1]].Was != "offen" {
		t.Fatalf("Rückgängig's answer: %+v", a)
	}

	// Nein: kept, nothing sent; nothing ticked: said, nothing sent
	a = telJSONPost(t, wt, url.Values{"tu": {"nein"}, "gruppe": {"kitasonnenschein"}, "id": telGruppenIDs[:2]})
	if len(homes.genommen()) != 2 || a.Zeilen[telGruppenIDs[0]].Was != telNein || a.Meldung != "2 abgelehnt · gemerkt, kommt nicht wieder" {
		t.Fatalf("Nein: %+v", a)
	}
	a = telJSONPost(t, wt, url.Values{"tu": {"nehmen"}, "id": telGruppenIDs[4:]}) // members of a group not ticked
	if len(homes.genommen()) != 2 || a.Meldung != saysTelefonbuchNichts || len(a.Zeilen) != 0 {
		t.Fatalf("nothing ticked: %+v", a)
	}
}

// Homes takes some lines and not others: each says why on its own row,
// in German; the bar says how many went and which did not.
func TestTelefonbuchFehlerJeZeile(t *testing.T) {
	wt, homes := telBox(t, nil)
	homes.stand = func(z telefonZeile) string { return map[string]string{"t1": "geaendert"}[z.UID] }
	a := telJSONPost(t, wt, url.Values{"tu": {"nehmen"}, "gruppe": {"fussballe2"}, "id": telGruppenIDs[2:4]})
	if a.Zeilen[telGruppenIDs[3]] != (telZeilenStand{Was: telVersucht, Text: "auf dem Telefon inzwischen geändert"}) || a.Zeilen[telGruppenIDs[2]].Was != telGenommen || !a.Fehler ||
		a.Meldung != "1 Kontakt: Gruppe „Fußball E2“ · dein Telefon trägt es ein · 1 auf dem Telefon inzwischen geändert" {
		t.Fatalf("a partial tap: %+v", a)
	}
	wt.w.HomesIntern = ""
	if a = telJSONPost(t, wt, url.Values{"tu": {"nehmen"}, "id": {idVon(telUeber, "p", "Lena Berg")}}); a.Meldung != saysTelefonbuchHomes || !a.Fehler {
		t.Fatalf("not connected: %+v", a)
	}
}
