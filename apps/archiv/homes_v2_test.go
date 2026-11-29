package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// vorschlagBox is eintragenBox with a card whose name suggests a relation.
func vorschlagBox(t *testing.T) (*webTest, *umfeldTest) {
	wt, ut, _, innen := eintragenBox(t)
	wt.w.PublicURL = "https://archiv.box.test/"
	ut.rad.haushalt["s.vcf"] = karteMit("s", "Sabine Roth (Mama von Lena)", "TEL:0155 5555 5555\r\n")
	ut.rad.haushalt["l.vcf"] = karteMit("l", "Lena Roth", "TEL:0156 6666 6666\r\n")
	ut.u.Runde(t.Context(), innen)
	return wt, ut
}

type bericht2 struct {
	Vertrag  int             `json:"vertrag"`
	Aufgaben *[]homesAufgabe `json:"aufgaben"`
	Bericht  json.RawMessage `json:"bericht"`
	Zeichen  string          `json:"zeichen"`
}

func homesV2Holen(t *testing.T, wt *webTest) (bericht2, homesBericht) {
	t.Helper()
	rec := wt.rufe("GET", homesV2Pfad+"?person=anna", homesKey, nil)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("contract 2: %d %s", rec.Code, rec.Body)
	}
	var a bericht2
	var b homesBericht
	if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil || a.Vertrag != 2 || json.Unmarshal(a.Bericht, &b) != nil {
		t.Fatalf("contract 2: %v %s", err, rec.Body)
	}
	if a.Zeichen != homesZeichen("homes-geheim", berichtVersion, string(a.Bericht)) {
		t.Fatalf("zeichen does not hold over the bytes sent: %s", rec.Body)
	}
	for _, z := range b.Zeilen {
		if z.Stand.IsZero() || z.Text == "" || (z.Zahl == nil) == (z.Datum == "") || z.Link != "" && !strings.HasPrefix(z.Link, "https://") {
			t.Fatalf("a row outside the contract: %+v", z)
		}
	}
	return a, b
}

func berichtZeileVon(b homesBericht, id string) (berichtZeile, bool) {
	for _, z := range b.Zeilen {
		if z.ID == id {
			return z, true
		}
	}
	return berichtZeile{}, false
}

// Contract 2's report (homes ADR 0005 §3): counts and dates, each dated,
// signed; what lies outside the vault also while closed, what is computed
// inside only while open; never a name.
func TestHomesV2Bericht(t *testing.T) {
	wt, ut := vorschlagBox(t)
	wt.w.Letzte = t.TempDir()
	os.MkdirAll(filepath.Join(wt.w.Letzte, "signal"), 0o700)
	os.WriteFile(filepath.Join(wt.w.Letzte, "signal", "signal.backup.age"), []byte("x"), 0o600)
	wt.w.Protokoll.Eingelesen("whatsapp", "w.zip", Zahlen{WhatsApp: 900}, *ut.jetzt)
	for _, c := range []struct {
		pfad string
		hdr  map[string]string
		code int
	}{
		{homesV2Pfad + "?person=anna", nil, http.StatusUnauthorized},
		{homesV2Pfad + "?person=anna", anna, http.StatusUnauthorized},
		{homesV2Pfad + "?person=ben", homesKey, http.StatusForbidden},
		{homesV2Pfad + "/gibtsnicht?person=anna", homesKey, http.StatusNotFound},
	} {
		if rec := wt.rufe("GET", c.pfad, c.hdr, nil); rec.Code != c.code {
			t.Errorf("%s: %d, want %d", c.pfad, rec.Code, c.code)
		}
	}
	a, b := homesV2Holen(t, wt)
	if !b.Offen || b.OffenBis == nil || a.Aufgaben == nil {
		t.Fatalf("open: %+v", b)
	}
	if z, ok := berichtZeileVon(b, "nachrichten.whatsapp"); !ok || *z.Zahl != wt.w.Protokoll.LetzterImport["whatsapp"].Summe || z.Text != "WhatsApp-Nachrichten gesichert" {
		t.Errorf("the import count: %+v", b.Zeilen)
	}
	if z, ok := berichtZeileVon(b, "sicherung.signal"); !ok || len(z.Datum) != 10 {
		t.Errorf("the kept backup: %+v", b.Zeilen)
	}
	if _, ok := berichtZeileVon(b, "vorschlaege"); !ok {
		t.Errorf("open, the suggestions' count is missing: %+v", b.Zeilen)
	}
	n := ut.u.Netz()
	n.mu.Lock()
	for _, k := range n.knoten {
		if len(k.Name) > 2 && strings.Contains(string(a.Bericht), k.Name) {
			t.Errorf("the report names %q", k.Name)
		}
	}
	n.mu.Unlock()

	wt.tt.Abschliessen(context.Background(), "t")
	_, b = homesV2Holen(t, wt)
	if b.Offen || b.OffenBis != nil {
		t.Fatalf("closed: %+v", b)
	}
	if _, ok := berichtZeileVon(b, "nachrichten.whatsapp"); !ok {
		t.Errorf("closed, the import count outside the vault is missing: %+v", b.Zeilen)
	}
	if _, ok := berichtZeileVon(b, "vorschlaege"); ok {
		t.Errorf("closed, a count from inside the vault: %+v", b.Zeilen)
	}
}

func vorschlaegeHolen(t *testing.T, wt *webTest, art string) (int, []homesVorschlag, string) {
	t.Helper()
	rec := wt.rufe("GET", homesV2Pfad+"/vorschlaege?person=anna&art="+art, homesKey, nil)
	var v struct {
		Zeilen []homesVorschlag `json:"zeilen"`
		Zu     bool             `json:"zu"`
	}
	json.Unmarshal(rec.Body.Bytes(), &v)
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%s: not no-store", art)
	}
	return rec.Code, v.Zeilen, rec.Body.String()
}

// The live suggestions (ADR 0005 §4, §7): only while open and granted,
// only for her, a source class as the reason, an opaque id.
func TestHomesV2Vorschlaege(t *testing.T) {
	wt, ut := vorschlagBox(t)
	if rec := wt.rufe("GET", homesV2Pfad+"/vorschlaege?person=ben&art=beziehung", homesKey, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("another person: %d", rec.Code)
	}
	if code, _, _ := vorschlaegeHolen(t, wt, "gibtsnicht"); code != http.StatusBadRequest {
		t.Fatalf("an unknown kind: %d", code)
	}
	n := ut.u.Netz()
	code, zs, body := vorschlaegeHolen(t, wt, "beziehung")
	bs := n.ErkannteBeziehungen()
	if code != http.StatusOK || len(zs) != min(len(bs), vorschlaegeSeite) || len(bs) == 0 {
		t.Fatalf("relations: %d, %d rows of %d\n%s", code, len(zs), len(bs), body)
	}
	for i, z := range zs {
		if len(z.ID) != 22 || z.X.Name == "" || z.Y == nil || z.Rolle == "" || !strings.HasPrefix(z.Warum, "https://archiv.box.test/tresor/kante?") ||
			(z.Quelle != "nachrichten" && z.Quelle != "karte") {
			t.Errorf("a row outside the contract: %+v", z)
		}
		if w := bs[i].Weil; w != "" && strings.Contains(body, w) {
			t.Errorf("the reason's text leaves the vault: %q", w)
		}
	}
	if code, zs, _ := vorschlaegeHolen(t, wt, "naehe"); code != http.StatusOK {
		t.Fatalf("naehe: %d", code)
	} else {
		for _, z := range zs {
			if z.Stufe != "nah" && z.Stufe != "sehr nah" || z.ID == "" {
				t.Errorf("a naehe row: %+v", z)
			}
		}
	}
	for _, art := range []string{"karte", "telefonbuch"} {
		if code, _, body := vorschlaegeHolen(t, wt, art); code != http.StatusOK {
			t.Fatalf("%s: %d %s", art, code, body)
		}
	}

	// not granted: as closed
	wt.tt.Abschliessen(context.Background(), "t")
	if code, _, body := vorschlaegeHolen(t, wt, "beziehung"); code != http.StatusLocked || !strings.Contains(body, `"zu":true`) {
		t.Fatalf("closed: %d %s", code, body)
	}
	ohne := alleWuensche()
	delete(ohne, progVorschlaege)
	if err := wt.tt.Tresor.Oeffnen(context.Background(), []byte(geheim), ohne); err != nil {
		t.Fatal(err)
	}
	wt.tt.bereit(t)
	if code, _, _ := vorschlaegeHolen(t, wt, "beziehung"); code != http.StatusLocked {
		t.Fatalf("without the grant: %d", code)
	}
}

func entscheidPosten(wt *webTest, am time.Time, nonce string, ids ...[2]string) (int, map[string]string) {
	p := map[string]any{"person": "anna", "am": am, "nonce": nonce}
	var is []map[string]string
	for _, x := range ids {
		is = append(is, map[string]string{"id": x[0], "antwort": x[1]})
	}
	p["ids"] = is
	b, _ := json.Marshal(p)
	d := base64.RawURLEncoding.EncodeToString(b)
	rec := wt.rufe("POST", homesV2Pfad+"/entscheiden", homesKey, url.Values{"d": {d}, "s": {homesZeichen("homes-geheim", entscheidVersion, d)}})
	var v struct {
		Ergebnis map[string]string `json:"ergebnis"`
	}
	json.Unmarshal(rec.Body.Bytes(), &v)
	return rec.Code, v.Ergebnis
}

// Her decisions come back signed, within two minutes, each nonce once;
// „Weiß ich nicht“ is kept on the pair, and the row is gone.
func TestHomesV2Entscheiden(t *testing.T) {
	wt, ut := vorschlagBox(t)
	_, zs, _ := vorschlaegeHolen(t, wt, "beziehung")
	if len(zs) == 0 {
		t.Fatal("no suggestion")
	}
	jetzt := *ut.jetzt
	if rec := wt.rufe("POST", homesV2Pfad+"/entscheiden", homesKey, url.Values{"d": {"x"}, "s": {"y"}}); rec.Code != http.StatusForbidden {
		t.Fatalf("unsigned: %d", rec.Code)
	}
	if code, _ := entscheidPosten(wt, jetzt.Add(-3*time.Minute), zufallHex(), [2]string{zs[0].ID, "weissnicht"}); code != http.StatusForbidden {
		t.Fatalf("too old: %d", code)
	}
	nonce := zufallHex()
	code, erg := entscheidPosten(wt, jetzt, nonce, [2]string{zs[0].ID, "weissnicht"}, [2]string{"gibtsnicht", "nein"})
	if code != http.StatusOK || erg[zs[0].ID] != "ok" || erg["gibtsnicht"] != "weg" {
		t.Fatalf("decided: %d %v", code, erg)
	}
	if code, _ := entscheidPosten(wt, jetzt, nonce, [2]string{zs[0].ID, "weissnicht"}); code != http.StatusForbidden {
		t.Fatalf("the same nonce twice: %d", code)
	}
	_, nach, _ := vorschlaegeHolen(t, wt, "beziehung")
	for _, z := range nach {
		if z.ID == zs[0].ID {
			t.Fatalf("„Weiß ich nicht“ still suggested: %+v", z)
		}
	}
	wt.tt.Abschliessen(context.Background(), "t")
	if code, _ := entscheidPosten(wt, jetzt, zufallHex(), [2]string{zs[1%len(zs)].ID, "nein"}); code != http.StatusLocked {
		t.Fatalf("closed: %d", code)
	}
}

// „Archiv öffnen“ in Homes (ADR 0005 §8): the opening goes back to the
// Homes page it came from, only on Homes' own host.
func TestZurueckNachHomes(t *testing.T) {
	wt := neuesWeb(t)
	wt.w.PublicURL = "https://archiv.box.test/"
	for z, want := range map[string]bool{"https://www.box.test/meine-daten": true, "http://www.box.test/": false, "https://boese.test/": false,
		"https://archiv.box.test/": false, "https://x@www.box.test/": false, "": false} {
		if got := wt.w.zurueckNach(z) != ""; got != want {
			t.Errorf("%q: %v", z, got)
		}
	}
	wt.oeffnen(t)
	wt.tt.Abschliessen(context.Background(), "t")
	zu := "https://www.box.test/meine-daten/archiv"
	if page := wt.rufe("GET", "/tresor?zurueck="+url.QueryEscape(zu), anna, nil).Body.String(); !strings.Contains(page, `<input type=hidden name=zurueck value="`+zu+`">`) {
		t.Fatalf("the closed page does not carry the way back:\n%s", page)
	}
	rec := wt.rufe("POST", "/tresor/oeffnen", anna, url.Values{"passwort": {geheim}, "zurueck": {zu}})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != zu {
		t.Fatalf("after opening: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	wt.tt.bereit(t)
	if page := wt.rufe("GET", "/tresor?zurueck="+url.QueryEscape(zu), anna, nil).Body.String(); !strings.Contains(page, "Zurück zu Homes") {
		t.Fatal("open, no way back to Homes")
	}
}
