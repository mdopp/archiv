package main

import (
	"bytes"
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeSQLite plays sqlite3: it writes zeilen (JSON) into the .output file
// and remembers each call; code non-zero fails as sqlite3 does.
type fakeSQLite struct {
	befehle []Befehl
	zeilen  string
	code    int
}

func (f *fakeSQLite) Run(ctx context.Context, b Befehl) (Ausgabe, error) {
	f.befehle = append(f.befehle, b)
	if f.code != 0 {
		return Ausgabe{Code: f.code, Text: "Error: no such table: message_vcard"}, nil
	}
	os.WriteFile(strings.TrimPrefix(b.Args[3], ".output "), []byte(f.zeilen), 0o600)
	return Ausgabe{}, nil
}

const waZeilen = `[{"art":"karte","id":"K1","am":1617444000000,"von":"491723333333","gruppe":"","wen":"BEGIN:VCARD\nVERSION:3.0\nFN:Paul Weber\nTEL;type=CELL;waid=4917444444444:+49 174 4444444\nEND:VCARD"},
{"art":"dazu","id":"S1:4917155555555","am":1617530400000,"von":"491723333333","gruppe":"Kita Sonnenschein","wen":"4917155555555"},
{"art":"karte","id":"K2","am":1617444000000,"von":"491701111111","gruppe":"","wen":"BEGIN:VCARD\nTEL:+49 176 6666666\nEND:VCARD"}]`

// The decrypted database is read read only and immutable (no journal
// beside it), its rows into a file of the work folder that is gone
// afterwards; the vault keeps the events (Nachrichten), a card she sent
// herself none; the log carries a count, never a number. sqlite3 failing
// (an older schema) keeps what was there and says why without data.
func TestEreignisseLesen(t *testing.T) {
	var logs bytes.Buffer
	log.SetOutput(io.MultiWriter(&logs, os.Stderr))
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	innen := testInnen(t)
	arbeit := innen.Arbeit()
	os.MkdirAll(arbeit, 0o700)
	db := filepath.Join(arbeit, "whatsapp-x.db")
	run := &fakeSQLite{zeilen: waZeilen}
	pb := &Postbote{Run: run}
	pb.ereignisseLesen(t.Context(), innen, arbeit, db, "whatsapp", "+49 170 1111111")
	b := run.befehle[0]
	if b.Pfad != "sqlite3" || !slices.Equal(b.Args[:3], []string{"-readonly", "-json", "file:" + db + "?immutable=1"}) || !strings.HasPrefix(b.Args[3], ".output "+arbeit+"/") ||
		!strings.Contains(b.Args[4], "s.action_type = 12") || !strings.Contains(b.Args[4], "m.from_me = 0") {
		t.Fatalf("sqlite3: %q", b.Args)
	}
	leer(t, arbeit, "the work folder")
	es := ereignisseLaden(innen)
	if len(es) != 2 || es[0].Art != ereignisKarte || !slices.Equal(es[0].Wen, []string{"+49 174 4444444"}) || es[0].Von != "491723333333" ||
		!es[0].Am.Equal(time.Date(2021, 4, 3, 10, 0, 0, 0, time.UTC)) || es[1].Art != ereignisDazu || es[1].Gruppe != "Kita Sonnenschein" {
		t.Fatalf("events: %+v", es)
	}
	if !strings.Contains(logs.String(), "3 Hinweise fürs Telefonbuch") {
		t.Fatalf("the log: %s", logs.String())
	}
	for _, geheim := range []string{"4917", "Paul", "Kita"} {
		if strings.Contains(logs.String(), geheim) {
			t.Errorf("the log carries %q", geheim)
		}
	}
	run.code = 1
	pb.ereignisseLesen(t.Context(), innen, arbeit, db, "whatsapp", "+49 170 1111111")
	if len(ereignisseLaden(innen)) != 2 || !strings.Contains(logs.String(), "no such table") {
		t.Fatalf("a failure: %s", logs.String())
	}
	leer(t, arbeit, "the work folder")

	if n := signalNummern(`[{"name":{"displayName":"Paul"},"phoneNumbers":[{"number":"+491744444444","type":"MOBILE"}]}]`); !slices.Equal(n, []string{"+491744444444"}) {
		t.Fatalf("Signal's shared contact: %q", n)
	}
	if n := signalNummern(`{"phoneNumbers":[{"number":"+491744444444"}]}`); len(n) != 1 {
		t.Fatalf("one shared contact: %q", n)
	}
}

// „Kennengelernt über“ from the events: Lena sent her Paul's card, Lena
// added Mia to a group; the reason says which and when; a sender two
// cards share, or one who is the contact itself, gives none; a name
// pattern goes first.
func TestUeberAusEreignissen(t *testing.T) {
	ks := kartenLesen("privat/", karteMit("l", "Lena Berg", "TEL:0172 3333333\r\n")+karteMit("p", "Paul Weber", "TEL:0174 4444444\r\n")+
		karteMit("m", "Mia Klein", "TEL:+49 155 5555555\r\n")+karteMit("x", "Xaver via Lena", "TEL:0174 4444445\r\n"))
	am := time.Date(2021, 4, 3, 10, 0, 0, 0, time.UTC)
	es := []kennEreignis{
		{Art: ereignisKarte, Von: "491723333333", Wen: []string{"+49 174 4444444"}, Am: am},
		{Art: ereignisDazu, Von: "491723333333", Wen: []string{"491555555555"}, Gruppe: "Kita", Am: am.AddDate(0, 0, 1)},
		{Art: ereignisKarte, Von: "491723333333", Wen: []string{"491723333333"}, Am: am},    // her own card
		{Art: ereignisKarte, Von: "491744444445", Wen: []string{"+49 174 4444444"}, Am: am}, // later than Lena's
	}
	got := ueberVorschlaege(ks, es)
	var zeilen []string
	for _, v := range got {
		zeilen = append(zeilen, v.Zeile.Name+"→"+v.Zeile.Nachher+": "+v.Weil)
	}
	want := []string{"Mia Klein→Lena Berg: Lena Berg hat Mia Klein am 4.4.2021 zur Gruppe „Kita“ hinzugefügt",
		"Paul Weber→Lena Berg: Lena Berg hat dir am 3.4.2021 diesen Kontakt geschickt",
		"Xaver via Lena→Lena Berg: „Xaver via Lena“ in deinem Telefonbuch"}
	if !slices.Equal(zeilen, want) {
		t.Fatalf("%q", zeilen)
	}
	zwei := append(slices.Clone(ks), kartenLesen("privat/", karteMit("l2", "Lene Wolf", "TEL:0172 3333333\r\n"))...)
	if got := ueberVorschlaege(zwei, es[:1]); slices.ContainsFunc(got, func(v telVorschlag) bool { return v.Zeile.UID == "p" }) {
		t.Fatalf("a shared number named someone: %+v", got)
	}
}
