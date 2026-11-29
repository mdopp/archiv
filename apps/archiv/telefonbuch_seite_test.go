package main

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mdopp/archiv/apps/archiv/tresor"
)

// fakeTelefonbuch is Homes' POST /intern/telefonbuch (homes
// internal/uebernahme/telefonbuch.go): it checks the signature with
// anna's archive secret under its own prefix, each nonce once, and
// answers each line's stand (stand, else angenommen).
type fakeTelefonbuch struct {
	*httptest.Server
	mu      sync.Mutex
	roh     []string // each packet's decoded d, as sent
	pakete  []telefonPaket
	nonces  map[string]bool
	stand   func(telefonZeile) string
	warte   time.Duration
	danach  func() // after a packet was taken
	falsche int
}

func neuesTelefonbuch(t *testing.T) *fakeTelefonbuch {
	f := &fakeTelefonbuch{nonces: map[string]bool{}}
	f.Server = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		time.Sleep(f.warte)
		d, s := r.PostFormValue("d"), r.PostFormValue("s")
		m := hmac.New(sha256.New, []byte("homes-geheim"))
		m.Write([]byte("archiv-telefonbuch-1." + d))
		b, _ := base64.RawURLEncoding.DecodeString(d)
		var p telefonPaket
		if r.Method != "POST" || r.URL.Path != "/intern/telefonbuch" || s != base64.RawURLEncoding.EncodeToString(m.Sum(nil)) ||
			json.Unmarshal(b, &p) != nil || f.nonces[p.Nonce] || len(p.Nonce) < 16 || len(p.Zeilen) > 200 {
			f.falsche++
			http.Error(rw, `{"ok":false,"grund":"kein gültiges Paket des Archivs"}`, http.StatusUnauthorized)
			return
		}
		f.nonces[p.Nonce] = true
		f.roh, f.pakete = append(f.roh, string(b)), append(f.pakete, p)
		var zs []map[string]string
		for _, z := range p.Zeilen {
			st := "angenommen"
			if f.stand != nil {
				st = cmp.Or(f.stand(z), st)
			}
			zs = append(zs, map[string]string{"uid": z.UID, "art": z.Art, "stand": st})
		}
		if f.danach != nil {
			f.danach()
		}
		json.NewEncoder(rw).Encode(map[string]any{"ok": true, "zeilen": zs})
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeTelefonbuch) genommen() []telefonPaket {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.pakete)
}

// telBox is anna's open archive with telefonbuchNetz's net and phone
// cards in the vault and a fake Homes.
func telBox(t *testing.T, freigaben tresor.Freigaben) (*webTest, *fakeTelefonbuch) {
	t.Helper()
	wt := neuesWeb(t)
	wt.oeffnen(t)
	if freigaben != nil {
		wt.tt.Abschliessen(context.Background(), "t")
		if err := wt.tt.Tresor.Oeffnen(context.Background(), []byte(geheim), freigaben); err != nil {
			t.Fatal(err)
		}
		wt.tt.bereit(t)
	}
	innen := wt.tt.alles
	tab, _ := telefonbuchNetz()
	tab.Format, tab.Version = netzFormat, netzVersion
	if err := innen.jsonSchreiben(fachNetz, tab); err != nil {
		t.Fatal(err)
	}
	innen.jsonSchreiben(fachVerstorben, map[string]time.Time{"privat/o": time.Now()})
	innen.jsonSchreiben(fachVerborgen, map[string]string{"privat/v": verbergenAus})
	store := neueKontaktablage()
	for _, k := range telefonbuchKarten {
		store.Karten[k[0]] = &Karte{UID: k[0], Name: k[1], Href: k[0] + ".vcf", Daten: karteMit(k[0], k[1], k[2])}
	}
	weg := time.Now()
	store.Karten["gone"] = &Karte{UID: "gone", Name: "Gerd Gone", Href: "gone.vcf", Daten: karteMit("gone", "Gerd Gone", ""), GeloeschtAm: &weg}
	if err := store.speichern(innen); err != nil {
		t.Fatal(err)
	}
	homes := neuesTelefonbuch(t)
	jetzt := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	u := &Umfeld{URL: "http://immich.invalid", Now: func() time.Time { return jetzt }}
	wt.w.Umfeld, wt.w.HomesIntern, wt.w.Now, wt.w.PublicURL = u, homes.URL, func() time.Time { return jetzt }, "https://archiv.box.test"
	u.laden(innen)
	return wt, homes
}

// telPost is a tap of the tab, followed as a browser does.
func telPost(t *testing.T, wt *webTest, form url.Values) string {
	t.Helper()
	_, page := wt.folgen(t, wt.rufe("POST", telefonbuchPfad, anna, form))
	return page
}

func idVon(art, uid, nachher string) string { return art + "|" + uid + "|" + klar(nachher) }

// The tab: the three sections, each row with its reason, never a
// household card, her own, a deceased's or one deleted on the phone; the
// line under Fragen and Homes' count task, a number and no name.
func TestTelefonbuchTab(t *testing.T) {
	wt, homes := telBox(t, nil)
	page := wt.rufe("GET", telefonbuchTabPfad, anna, nil).Body.String()
	for _, want := range []string{`href="/tresor?tab=telefonbuch" aria-current=page>Telefonbuch`, "Alle Gruppen auswählen", "<b>Kita Sonnenschein</b><span class=k>2 deiner Kontakte · zuletzt aktiv: Oktober 2026</span>",
		"„🌞 Kita Sonnenschein 2023/24 🌞“ · aus dem Gruppennamen", `name=id value="gruppe|l|kitasonnenschein" checked>Lena Berg</label>`,
		"Paul via Lena – kennengelernt über Lena Berg?", "Zwei Thomas:", `name="z.zusatz|t1|fussballe2" value="Fußball E2" maxlength=40`, saysTelefonbuchWozu} {
		if !strings.Contains(page, esc(want)) && !strings.Contains(page, want) {
			t.Fatalf("%q missing:\n%s", want, page)
		}
	}
	for _, nie := range []string{"Hanna Haus", "Gerd Gone", "Anna Berg", "Opa Karl", "Vera Versteckt", "0172"} {
		if strings.Contains(page, nie) {
			t.Errorf("the tab shows %q", nie)
		}
	}
	if start := wt.rufe("GET", "/tresor", anna, nil).Body.String(); !strings.Contains(start, `<a href="/tresor?tab=telefonbuch">5 Vorschläge fürs Telefonbuch ›</a>`) {
		t.Errorf("no line under Fragen")
	}
	a := homesHolen(t, wt)
	// one row says what waits; the phone book's suggestions are counted in it, a number, no name
	n := 0
	fmt.Sscanf(regexp.MustCompile(`\d+ Vorschläge`).FindString(homesZeile(a, "wartet").Titel), "%d", &n)
	if n < 5 || homesZeile(a, "wartet").Link != "https://archiv.box.test/tresor" {
		t.Fatalf("the count task: %+v", a.Aufgaben)
	}
	if len(homes.genommen()) != 0 {
		t.Fatal("looking sent something")
	}
}

// One tap: the group's ticked members go to Homes in one packet of
// exactly the contract's fields — no title, reason, number or member
// list — signed for anna; the untied member is a no; the page says it in
// a toast with Rückgängig, and neither comes back. Rückgängig sends the
// reverse, and the suggestion is there again.
func TestTelefonbuchNehmen(t *testing.T) {
	wt, homes := telBox(t, nil)
	page := telPost(t, wt, url.Values{"tu": {"nehmen"}, "gruppe": {"kitasonnenschein"}, "id": {idVon(telGruppe, "l", "Kita Sonnenschein")}})
	ps := homes.genommen()
	if len(ps) != 1 || ps[0].Person != "anna" || len(ps[0].Zeilen) != 1 ||
		ps[0].Zeilen[0] != (telefonZeile{UID: "l", Name: "Lena Berg", Art: telGruppe, Vorher: "", Nachher: "Kita Sonnenschein"}) {
		t.Fatalf("the packet: %+v", ps)
	}
	var roh map[string]json.RawMessage
	json.Unmarshal([]byte(homes.roh[0]), &roh)
	var zeilen []map[string]json.RawMessage
	json.Unmarshal(roh["zeilen"], &zeilen)
	if keys := slices.Sorted(mapsKeys(roh)); !slices.Equal(keys, []string{"am", "nonce", "person", "zeilen"}) || !slices.Equal(slices.Sorted(mapsKeys(zeilen[0])), []string{"art", "nachher", "name", "uid", "vorher"}) {
		t.Fatalf("fields beyond the contract: %s", homes.roh[0])
	}
	for _, geheim := range []string{"🌞", "2023", "0172", "0170", "Paul", "Thomas", "Gruppe „", "\"1\"", "Weil"} {
		if strings.Contains(homes.roh[0], geheim) {
			t.Errorf("the packet carries %q: %s", geheim, homes.roh[0])
		}
	}
	if !strings.Contains(page, "✓ 1 Kontakt: Gruppe „Kita Sonnenschein“ · dein Telefon trägt es ein") || !strings.Contains(page, `value=zurueck`) {
		t.Fatalf("no toast:\n%s", page)
	}
	if strings.Contains(page, "Kita Sonnenschein</b>") {
		t.Fatal("the group came back, though Paul was untied (a no) and Lena taken")
	}
	es := map[string]telEntscheid{}
	wt.tt.alles.jsonLesen(fachTelefonbuch, &es)
	if es[idVon(telGruppe, "l", "Kita Sonnenschein")].Was != telGenommen || es[idVon(telGruppe, "p", "Kita Sonnenschein")].Was != telNein {
		t.Fatalf("the vault keeps: %+v", es)
	}

	page = telPost(t, wt, url.Values{"tu": {"zurueck"}, "id": {idVon(telGruppe, "l", "Kita Sonnenschein")}})
	ps = homes.genommen()
	if len(ps) != 2 || ps[1].Zeilen[0] != (telefonZeile{UID: "l", Name: "Lena Berg", Art: telGruppe, Vorher: "Kita Sonnenschein", Nachher: ""}) || ps[1].Nonce == ps[0].Nonce {
		t.Fatalf("Rückgängig: %+v", ps)
	}
	if !strings.Contains(page, saysTelefonbuchZurueck) || !strings.Contains(page, `name=id value="gruppe|l|kitasonnenschein"`) {
		t.Fatalf("not taken back:\n%s", page)
	}

	// Über and a Zusatz as she edited it; markup is not sent
	telPost(t, wt, url.Values{"tu": {"nehmen"}, "id": {idVon(telUeber, "p", "Lena Berg")}})
	telPost(t, wt, url.Values{"tu": {"nehmen"}, "id": {idVon(telZusatz, "t1", "Fußball E2"), idVon(telZusatz, "t2", "Kita Sonnenschein")},
		"z." + idVon(telZusatz, "t1", "Fußball E2"): {"  Fußball  "}, "z." + idVon(telZusatz, "t2", "Kita Sonnenschein"): {"<b>"}})
	ps = homes.genommen()
	if len(ps) != 4 || ps[2].Zeilen[0].Art != telUeber || ps[2].Zeilen[0].Nachher != "Lena Berg" ||
		len(ps[3].Zeilen) != 1 || ps[3].Zeilen[0] != (telefonZeile{UID: "t1", Name: "Thomas Müller", Art: telZusatz, Nachher: "Fußball"}) {
		t.Fatalf("Über and Zusatz: %+v", ps[2:])
	}
}

func mapsKeys[V any](m map[string]V) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// Homes takes some lines and not others: each row says why in German,
// those stay suggestions; Homes down, too slow or not connected: the
// toast says nothing was changed and what to do, nothing is kept as taken.
func TestTelefonbuchFehler(t *testing.T) {
	wt, homes := telBox(t, nil)
	homes.stand = func(z telefonZeile) string {
		return map[string]string{"t1": "geaendert", "l": "wartet"}[z.UID]
	}
	page := telPost(t, wt, url.Values{"tu": {"nehmen"}, "gruppe": {"fussballe2"}, "id": {idVon(telGruppe, "l", "Fußball E2"), idVon(telGruppe, "t1", "Fußball E2")}})
	for _, want := range []string{"1 auf dem Telefon inzwischen geändert", "1 eine Änderung daran wartet schon auf dein Telefon", `<span class="k fehler tb-stand">auf dem Telefon inzwischen geändert</span>`, "<b>Fußball E2</b>"} {
		if !strings.Contains(page, esc(want)) && !strings.Contains(page, want) {
			t.Fatalf("%q missing:\n%s", want, page)
		}
	}
	homes.stand = func(z telefonZeile) string { return map[string]string{"t1": "geaendert"}[z.UID] }
	page = telPost(t, wt, url.Values{"tu": {"nehmen"}, "gruppe": {"fussballe2"}, "id": {idVon(telGruppe, "l", "Fußball E2"), idVon(telGruppe, "t1", "Fußball E2")}})
	if !strings.Contains(page, "✓ 1 Kontakt: Gruppe „Fußball E2“ · dein Telefon trägt es ein · 1 auf dem Telefon inzwischen geändert") {
		t.Fatalf("a partial tap:\n%s", page)
	}

	for _, c := range []struct {
		name string
		vor  func()
		want string
	}{
		{"slow", func() { homesFrist, homes.warte = 50*time.Millisecond, 300*time.Millisecond }, saysTelefonbuchZeit},
		{"down", func() { homesFrist, homes.warte = 10*time.Second, 0; homes.Close() }, saysTelefonbuchWeg},
		{"not connected", func() { wt.w.HomesIntern = "" }, saysTelefonbuchHomes},
	} {
		c.vor()
		page := telPost(t, wt, url.Values{"tu": {"nehmen"}, "id": {idVon(telUeber, "p", "Lena Berg")}})
		if !strings.Contains(page, esc(c.want)) || !strings.Contains(page, `role=alert`) || !strings.Contains(page, "Paul via Lena – kennengelernt über Lena Berg?") {
			t.Fatalf("%s:\n%s", c.name, page)
		}
	}
	homesFrist = 10 * time.Second
}

// Übernehmen with more than a packet's lines (here two) goes in packets,
// each with a new nonce; the vault locked after the first stops it
// there, and the bar says the rest was not sent.
func TestTelefonbuchAlle(t *testing.T) {
	wt, homes := telBox(t, nil)
	alt := telefonbuchPaket
	telefonbuchPaket = 2
	t.Cleanup(func() { telefonbuchPaket = alt })
	homes.danach = func() { wt.tt.Abschliessen(context.Background(), "test") }
	rec := wt.rufe("POST", telefonbuchPfad, telJSON, telAlleGruppen(wt))
	var a telAntwort
	json.Unmarshal(rec.Body.Bytes(), &a)
	if n := len(homes.genommen()); n != 1 || rec.Code != http.StatusLocked || a.Meldung != saysTelefonbuchHalb || !a.Fehler {
		t.Fatalf("locked in the middle: %d packets, %d %s", n, rec.Code, rec.Body)
	}

	wt2, homes2 := telBox(t, nil)
	telPost(t, wt2, telAlleGruppen(wt2))
	ps := homes2.genommen()
	if len(ps) != 3 || ps[0].Nonce == ps[1].Nonce {
		t.Fatalf("six lines in packets of two: %d", len(ps))
	}
	if page := wt2.rufe("GET", telefonbuchTabPfad, anna, nil).Body.String(); !strings.Contains(page, "Gruppen (1)") || strings.Contains(page, `data-such="kita`) || !strings.Contains(page, "Übernommen und abgelehnt (6)") {
		t.Fatalf("after all:\n%s", page)
	}
}

// Without the grant the tab says so and nothing is read or sent; with
// the vault closed the tap is refused and sends nothing.
func TestTelefonbuchOhneFreigabe(t *testing.T) {
	ohne := alleWuensche()
	delete(ohne, progTelefonbuch)
	wt, homes := telBox(t, ohne)
	if page := wt.rufe("GET", telefonbuchTabPfad, anna, nil).Body.String(); !strings.Contains(page, esc(saysTelefonbuchFrei)) || strings.Contains(page, "Lena Berg") {
		t.Fatalf("without the grant:\n%s", page)
	}
	if rec := wt.rufe("POST", telefonbuchPfad, anna, url.Values{"tu": {"alle"}}); rec.Code != http.StatusForbidden {
		t.Fatalf("a tap without the grant: %d", rec.Code)
	}
	a := homesHolen(t, wt)
	if a.Aufgaben != nil && slices.ContainsFunc(*a.Aufgaben, func(x homesAufgabe) bool { return x.ID == "telefonbuch" }) {
		t.Fatal("a count task without the program")
	}
	wt.tt.Abschliessen(context.Background(), "t")
	if rec := wt.rufe("POST", telefonbuchPfad, anna, url.Values{"tu": {"alle"}}); rec.Code != http.StatusLocked {
		t.Fatalf("closed: %d", rec.Code)
	}
	if len(homes.genommen()) != 0 || homes.falsche != 0 {
		t.Fatal("something was sent")
	}
}
