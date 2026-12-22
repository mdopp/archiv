package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// zuesWeb is anna's closed archive with the vault's clock on the page too.
func zuesWeb(t *testing.T) *webTest {
	wt := neuesWeb(t)
	wt.w.Now = wt.tt.uhr.Now
	wt.w.PublicURL = "https://archiv.box.test/"
	wt.oeffnen(t)
	wt.rufe("POST", "/tresor/abschliessen", anna, url.Values{})
	return wt
}

func (wt *webTest) mitPasswort(pw string) int {
	return wt.rufe("POST", "/tresor/oeffnen", anna, url.Values{"passwort": {pw}}).Code
}

// Guessing: after five wrong passwords, also at once, the next waits, the
// right one too; the fingerprint opens meanwhile; the wait doubles, ends
// at fifteen minutes, and a success forgets it.
func TestWrongPasswordsInARowWait(t *testing.T) {
	wt := zuesWeb(t)
	codes := map[int]int{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			c := wt.mitPasswort("falsch-falsch-falsch")
			mu.Lock()
			codes[c]++
			mu.Unlock()
		})
	}
	wg.Wait()
	if codes[http.StatusForbidden] != 5 || codes[http.StatusTooManyRequests] != 7 {
		t.Fatalf("twelve at once: %v", codes)
	}
	rec := wt.rufe("POST", "/tresor/oeffnen", anna, url.Values{"passwort": {geheim}})
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), "Warte 1 Minute, dann") || wt.tt.Stand().Zustand != Verschlossen {
		t.Fatalf("the sixth: %d", rec.Code)
	}
	wt.tt.uhr.vor(61 * time.Second)
	if c := wt.mitPasswort("falsch-falsch-falsch"); c != http.StatusForbidden {
		t.Fatalf("after a minute: %d", c)
	}
	wt.tt.uhr.vor(61 * time.Second)
	if c := wt.mitPasswort(geheim); c != http.StatusTooManyRequests {
		t.Fatalf("the second wait is no longer than the first: %d", c)
	}
	os.MkdirAll(filepath.Dir(wt.w.Passkeys.Datei), 0o700)
	os.WriteFile(wt.w.Passkeys.Datei, []byte(passkeyAlt), 0o600)
	if rec := mitPasskey(wt, "cred-alt", 7); rec.Code != http.StatusSeeOther {
		t.Fatalf("the fingerprint waits too: %d", rec.Code)
	}
	wt.tt.bereit(t)
	wt.rufe("POST", "/tresor/abschliessen", anna, url.Values{})
	wt.tt.uhr.vor(2 * time.Minute)
	if c := wt.mitPasswort(geheim); c != http.StatusSeeOther {
		t.Fatalf("after the wait: %d", c)
	}
	if wt.w.bremse.falsch != 0 {
		t.Fatal("a success does not forget the wrong ones")
	}
	b, jetzt := &bremse{falsch: 400}, time.Now()
	if b.war(false, jetzt); b.bis.Sub(jetzt) != 15*time.Minute {
		t.Fatalf("the longest wait: %v", b.bis.Sub(jetzt))
	}
}

// A form another site posts is refused also when the browser sends no
// Origin but says where it comes from; nothing opens, closes or is kept.
func TestAnotherSitesFormIsRefusedWithoutAnOrigin(t *testing.T) {
	wt := zuesWeb(t)
	mit := func(k ...string) map[string]string {
		h := map[string]string{proxyHeader: "s3cret", "Remote-User": "anna"}
		for i := 0; i < len(k); i += 2 {
			h[k[i]] = k[i+1]
		}
		return h
	}
	fremd := []map[string]string{mit("Sec-Fetch-Site", "cross-site"), mit("Sec-Fetch-Site", "same-site"), mit("Origin", "null"), mit("Origin", "null", "Sec-Fetch-Site", "cross-site"), mit("Origin", "https://www.box.test", "X-Forwarded-Host", "archiv.box.test")}
	auf := url.Values{"passwort": {geheim}}
	for _, h := range fremd {
		if rec := wt.rufe("POST", "/tresor/oeffnen", h, auf); rec.Code != http.StatusForbidden || wt.tt.Stand().Zustand != Verschlossen {
			t.Fatalf("%v opened: %d", h, rec.Code)
		}
	}
	if rec := wt.rufe("POST", "/tresor/oeffnen", mit("Sec-Fetch-Site", "same-origin"), auf); rec.Code != http.StatusSeeOther {
		t.Fatalf("its own form: %d", rec.Code)
	}
	wt.tt.bereit(t)
	for _, h := range fremd {
		for _, pfad := range []string{"/tresor/abschliessen", "/tresor/passkey/neu", "/tresor/passkey/weg"} {
			if rec := wt.rufe("POST", pfad, h, browserHuelle); rec.Code != http.StatusForbidden || wt.tt.Stand().Zustand != Offen || len(wt.w.Passkeys.Liste()) != 0 {
				t.Fatalf("%v %s: %d", h, pfad, rec.Code)
			}
		}
	}
}

// Every page says what may run on it: its own scripts by their hash, no
// frame, no other site; the door's forms lead here and to Homes.
func TestThePagesSayWhatMayRun(t *testing.T) {
	wt := zuesWeb(t)
	for _, pfad := range []string{"/tresor", "/tresor/quellen", freigabenPfad} {
		rec := wt.rufe("GET", pfad, anna, nil)
		h := rec.Header()
		csp := strings.Join(h.Values("Content-Security-Policy"), "\n")
		ms := regexp.MustCompile(`(?s)<script[^>]*>(.*?)</script>`).FindAllStringSubmatch(rec.Body.String(), -1)
		for _, m := range ms {
			if s := sha256.Sum256([]byte(m[1])); !strings.Contains(csp, "'sha256-"+base64.StdEncoding.EncodeToString(s[:])+"'") {
				t.Fatalf("%s: a script of the page may not run: %.80s", pfad, m[1])
			}
		}
		for _, want := range []string{"default-src 'none'", "frame-ancestors 'none'", "base-uri 'none'", "connect-src 'self'"} {
			if !strings.Contains(csp, want) {
				t.Fatalf("%s lacks %s: %s", pfad, want, csp)
			}
		}
		if len(ms) < 4 || strings.Contains(csp, "script-src 'unsafe-inline'") || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Referrer-Policy") != "same-origin" || h.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: %d scripts, %v", pfad, len(ms), h)
		}
	}
	if csp := wt.rufe("GET", "/tresor", anna, nil).Header().Values("Content-Security-Policy"); csp[0] != "form-action 'self' https://www.box.test" {
		t.Fatalf("the door's forms: %q", csp)
	}
}

// The page's own fetches (something changed, every 30 s) are not use: an
// open tab does not keep the vault open past its two hours.
func TestAnOpenTabDoesNotKeepTheVaultOpen(t *testing.T) {
	wt := zuesWeb(t)
	wt.mitPasswort(geheim)
	wt.tt.bereit(t)
	live := map[string]string{proxyHeader: "s3cret", "Remote-User": "anna", "X-Archiv-Live": "1"}
	for range 13 {
		wt.tt.uhr.vor(10 * time.Minute)
		wt.rufe("GET", "/tresor", live, nil)
	}
	wt.tt.Pruefen(t.Context())
	if wt.tt.Stand().Zustand != Verschlossen {
		t.Fatal("still open after two hours without use")
	}
	if !strings.Contains(skript, "headers:{'X-Archiv-Live':'1'}") {
		t.Fatal("the page does not say that its fetch is not use")
	}
}

// Neither the password nor a passkey's secret reaches the log, on any way
// in: wrong, right, a vault that fails, a passkey unknown, kept, wrong.
func TestTheDoorLogsNoSecret(t *testing.T) {
	wt := zuesWeb(t)
	var buf bytes.Buffer
	alt := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(alt)
	os.MkdirAll(filepath.Dir(wt.w.Passkeys.Datei), 0o700)
	os.WriteFile(wt.w.Passkeys.Datei, []byte(passkeyAlt), 0o600)
	wt.mitPasswort("falsch-falsch-falsch")
	mitPasskey(wt, "gibtsnicht", 7)
	mitPasskey(wt, "cred-alt", 8)
	for _, auf := range []func(){func() { wt.mitPasswort(geheim) }, func() { mitPasskey(wt, "cred-alt", 7) }} {
		wt.tt.mounter.mountErr = errors.New("mount: " + geheim)
		auf()
	}
	mitPasskey(wt, "cred-alt", 7)
	wt.tt.bereit(t)
	wt.rufe("POST", "/tresor/passkey/neu", anna, url.Values{"id": {"x"}, "wrapped": browserHuelle["wrapped"]})
	wt.rufe("POST", "/tresor/abschliessen", anna, url.Values{})
	if !strings.Contains(buf.String(), "öffnen mit Passkey: mount:") || !strings.Contains(buf.String(), "passkey speichern") {
		t.Fatalf("the failures are not in the log:\n%s", buf.String())
	}
	for _, g := range []string{geheim, "falsch-falsch", b64.EncodeToString(bytes.Repeat([]byte{7}, 32)), b64.EncodeToString(bytes.Repeat([]byte{8}, 32)), browserHuelle.Get("wrapped")} {
		if strings.Contains(buf.String(), g) {
			t.Fatalf("a secret in the log:\n%s", buf.String())
		}
	}
}
