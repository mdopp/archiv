package main

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mdopp/archiv/apps/archiv/tresor"
)

// „Seit dem letzten Mal“ (owner 2026-11-29): the open workplace says at
// the top what came in since the person's previous opening, per source,
// and the backup kept for a new phone, each a link to where it is seen; an
// item that is 0 is left out, a third opening without news says nothing
// of messages. The previous opening lies in the vault only, and the card
// is not on the closed page.
func TestSeitDemLetztenMal(t *testing.T) {
	wt := neuesWeb(t)
	wt.oeffnen(t)
	if page := wt.rufe("GET", "/tresor", anna, nil).Body.String(); strings.Contains(page, "id=ueberblick") {
		t.Fatalf("a card with nothing to say:\n%s", page)
	}
	// the newest Signal backup, kept for a new phone
	sig := filepath.Join(wt.w.Letzte, "signal", "signal-2026-11-28.backup.age")
	os.MkdirAll(filepath.Dir(sig), 0o755)
	os.WriteFile(sig, []byte("x"), 0o644)
	am := time.Date(2026, 11, 28, 9, 0, 0, 0, time.Local)
	os.Chtimes(sig, am, am)
	page := wt.rufe("GET", "/tresor", anna, nil).Body.String()
	for _, want := range []string{"<h2>Was dein Archiv für dich bewahrt</h2>", `<a href="/tresor/quellen#karte-signal">Signal-Sicherung vom 28.11. liegt für ein neues Handy bereit</a>`} {
		if !strings.Contains(page, want) {
			t.Fatalf("the first opening lacks %q:\n%s", want, page)
		}
	}
	if strings.Contains(page, "neue Nachrichten") {
		t.Fatalf("messages counted without a previous opening:\n%s", page)
	}
	if q := wt.rufe("GET", "/tresor/quellen", anna, nil).Body.String(); !strings.Contains(q, "Die neueste Sicherung vom 28.11.2026 liegt für ein neues Handy bereit.") {
		t.Fatalf("the Signal card does not say where the backup is:\n%s", q)
	}
	// while it was open, and after
	wt.w.Protokoll.Eingelesen("whatsapp", "w1", Zahlen{WhatsApp: 400}, wt.tt.Now())
	wt.rufe("GET", "/tresor", anna, nil) // seen in this session: not counted again
	wt.tt.Abschliessen(context.Background(), "t")
	wt.w.Protokoll.Eingelesen("whatsapp", "w2", Zahlen{WhatsApp: 900}, wt.tt.Now())
	wt.w.Protokoll.Eingelesen("mail", "m", Zahlen{Mails: 300}, wt.tt.Now())
	wt.w.Protokoll.Eingelesen("signal", "s", Zahlen{Signal: 40}, wt.tt.Now())
	if page := wt.rufe("GET", "/tresor", anna, nil).Body.String(); strings.Contains(page, "id=ueberblick") || strings.Contains(page, "neue Nachrichten") {
		t.Fatalf("the card on the closed page:\n%s", page)
	}
	filepath.WalkDir(wt.data, func(p string, d fs.DirEntry, err error) error { // the previous opening lies only in the vault
		if err == nil && !d.IsDir() && strings.Contains(p, "ueberblick") {
			t.Errorf("outside the vault: %s", p)
		}
		return nil
	})
	wt.tt.uhr.vor(time.Hour)
	oeffnenMit(t, wt, alleWuensche())
	page = wt.rufe("GET", "/tresor?m=offen", anna, nil).Body.String()
	for _, want := range []string{"<h2>Seit dem letzten Mal</h2>", `<a href="/nachrichten">1.240 neue Nachrichten</a> <span class=k>WhatsApp 900, Mail 300, Signal 40</span>`,
		"Zuletzt geöffnet am 01.11.2026", "Signal-Sicherung vom 28.11."} {
		if !strings.Contains(page, want) {
			t.Fatalf("the second opening lacks %q:\n%s", want, page)
		}
	}
	karte := page[strings.Index(page, "id=ueberblick"):]
	karte = karte[:strings.Index(karte, "</section>")]
	if strings.Contains(karte, "SMS") || strings.Contains(karte, "Kontakt") {
		t.Fatalf("an item that is 0:\n%s", page)
	}
	if i, j := strings.Index(page, "id=ueberblick"), strings.Index(page, "<nav class=unterseiten"); i < 0 || j >= 0 && i > j {
		t.Fatalf("the card is not at the top")
	}
	if tab := wt.rufe("GET", "/tresor?tab=stammbaum", anna, nil).Body.String(); strings.Contains(tab, "id=ueberblick") {
		t.Fatal("the card on another tab")
	}
	// a third opening without news: no messages, the backup stays
	wt.tt.Abschliessen(context.Background(), "t")
	wt.tt.uhr.vor(time.Hour)
	oeffnenMit(t, wt, alleWuensche())
	if page := wt.rufe("GET", "/tresor", anna, nil).Body.String(); strings.Contains(page, "neue Nachricht") || !strings.Contains(page, "Signal-Sicherung vom 28.11.") {
		t.Fatalf("the third opening:\n%s", page)
	}
	// without the program Importe there is no card
	wt.tt.Abschliessen(context.Background(), "t")
	ohne := alleWuensche()
	ohne[progImporte] = tresor.Rechte{}
	oeffnenMit(t, wt, ohne)
	if page := wt.rufe("GET", "/tresor", anna, nil).Body.String(); strings.Contains(page, "id=ueberblick") {
		t.Fatal("a card without a grant")
	}
}

// The contacts the phone deleted since last time are counted, one by one.
func TestGeretteteKontakteSeitDemLetztenMal(t *testing.T) {
	for _, c := range []struct {
		weg  []Geloescht
		seit time.Time
		want string
	}{
		{[]Geloescht{{Name: "Ben", Am: time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)}}, time.Time{}, "1 Kontakt gerettet, den dein Handy gelöscht hat"},
		{[]Geloescht{{Name: "Ben", Am: time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)}, {Name: "Cleo", Am: time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)},
			{Name: "Dora", Am: time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC)}}, time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC), "2 Kontakte gerettet, die dein Handy gelöscht hat"},
	} {
		if got := geretteteZeile(c.weg, c.seit); !strings.Contains(got, c.want) || !strings.Contains(got, `href="/tresor/quellen#karte-kontakte"`) || strings.Contains(got, "Ben") {
			t.Errorf("%v since %v: %q, want %q", c.weg, c.seit, got, c.want)
		}
	}
	if got := geretteteZeile([]Geloescht{{Name: "Ben", Am: time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)}}, time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)); got != "" {
		t.Errorf("none since: %q", got)
	}
}

func oeffnenMit(t *testing.T, wt *webTest, f tresor.Freigaben) {
	t.Helper()
	if err := wt.tt.Tresor.Oeffnen(context.Background(), []byte(geheim), f); err != nil {
		t.Fatal(err)
	}
	wt.tt.bereit(t)
}
