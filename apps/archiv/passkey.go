package main

import (
	"cmp"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Passkeys open the vault without typing the archive password (owner,
// 2026-11-02). A passkey with the WebAuthn PRF extension gives the browser
// a secret only that passkey produces, for a salt we choose and only on
// this site. The box keeps the archive password encrypted with a key made
// from that secret (HKDF, then AES-GCM), outside the vault in
// /data/schluessel/passkeys.json. To open, the page asks the passkey for
// the secret and sends it; the box unwraps the password and opens the
// vault as if it had been typed. Without the passkey the stored blob is
// noise, also to root on the box.
//
// The box does not check the WebAuthn signature: it has nothing to grant
// on its own, only the secret decides, and the browser hands the secret
// only to this site (the rpId) after the person's fingerprint or PIN
// (userVerification: required). The password stays the way in when the
// phone is gone. While the vault is open, the box can read it either way.
//
// A passkey is added right after the password opened the vault, on the
// person's tap: the page still holds the password that just opened it,
// wraps it itself and sends only the result (tuer.go), so the box keeps
// nothing for it and never sees that passkey's secret then.

type passkeyEintrag struct {
	ID      string    `json:"id"`   // the credential id, base64url
	Name    string    `json:"name"` // what the page shows
	Salt    []byte    `json:"salt"` // the PRF input
	Nonce   []byte    `json:"nonce"`
	Wrapped []byte    `json:"wrapped"` // the archive password, AES-GCM under HKDF(PRF output)
	Am      time.Time `json:"am"`
}

type Passkeys struct {
	Datei string
	mu    sync.Mutex
}

func (p *Passkeys) laden() ([]passkeyEintrag, error) {
	b, err := os.ReadFile(p.Datei)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var l []passkeyEintrag
	return l, json.Unmarshal(b, &l)
}

func (p *Passkeys) Liste() []passkeyEintrag {
	p.mu.Lock()
	defer p.mu.Unlock()
	l, err := p.laden()
	if err != nil {
		log.Printf("archiv: passkeys: %v", err)
	}
	return l
}

func (p *Passkeys) speichern(l []passkeyEintrag) error {
	if err := os.MkdirAll(filepath.Dir(p.Datei), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(l, "", "  ")
	return schreibenAtomar(p.Datei, b, 0o600)
}

func passkeySchluessel(prf, salt []byte, id string) (cipher.AEAD, error) {
	if len(prf) < 32 {
		return nil, errors.New("PRF-Ausgabe zu kurz")
	}
	k, err := hkdf.Key(sha256.New, prf, salt, "archiv-tresor-v1 "+id, 32)
	if err != nil {
		return nil, err
	}
	b, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

// Hinzufuegen keeps e, in the place of one with the same id.
func (p *Passkeys) Hinzufuegen(e passkeyEintrag) error {
	if e.ID == "" || len(e.ID) > 2048 || len(e.Salt) != 32 || len(e.Nonce) != 12 || len(e.Wrapped) <= 16 || len(e.Wrapped) > 4096 {
		return errors.New("Passkey unvollständig")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	l, err := p.laden()
	if err != nil {
		return err
	}
	out := l[:0]
	for _, x := range l {
		if x.ID != e.ID {
			out = append(out, x)
		}
	}
	return p.speichern(append(out, e))
}

var errPasskeyUnbekannt = errors.New("unbekannter Passkey")

// Passwort unwraps the archive password with one passkey's PRF output.
func (p *Passkeys) Passwort(id string, prf []byte) ([]byte, error) {
	for _, e := range p.Liste() {
		if e.ID != id {
			continue
		}
		g, err := passkeySchluessel(prf, e.Salt, id)
		if err != nil {
			return nil, err
		}
		return g.Open(nil, e.Nonce, e.Wrapped, []byte(id))
	}
	return nil, errPasskeyUnbekannt
}

func (p *Passkeys) Entfernen(id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	l, err := p.laden()
	if err != nil {
		return err
	}
	out := l[:0]
	for _, x := range l {
		if x.ID != id {
			out = append(out, x)
		}
	}
	return p.speichern(out)
}

var b64 = base64.RawURLEncoding

func b64lesen(s string) []byte {
	b, err := b64.DecodeString(strings.TrimRight(s, "="))
	if err != nil {
		return nil
	}
	return b
}

const (
	saysPasskeyFalsch    = "Mit diesem Fingerabdruck ließ sich das Archiv nicht öffnen. Nimm dein Archiv-Passwort."
	saysPasskeyKannNicht = "Dieses Gerät kann das leider nicht. Dein Archiv ist trotzdem offen; nächstes Mal nimmst du wieder das Archiv-Passwort."
)

// passkeyOptionen: what the page needs for WebAuthn — the rpId (this host),
// a fresh challenge and salt, and the stored passkeys with their salts.
func (w *Web) passkeyOptionen(rw http.ResponseWriter, r *http.Request) {
	host := r.Header.Get("X-Forwarded-Host")
	if host == "" {
		host = r.Host
	}
	if i := strings.LastIndex(host, ":"); i > 0 && !strings.Contains(host[i:], "]") {
		host = host[:i]
	}
	zufaellig := func(n int) string { b := make([]byte, n); rand.Read(b); return b64.EncodeToString(b) }
	type cred struct {
		ID   string `json:"id"`
		Salt string `json:"salt"`
	}
	var creds []cred
	for _, e := range w.Passkeys.Liste() {
		creds = append(creds, cred{ID: e.ID, Salt: b64.EncodeToString(e.Salt)})
	}
	rw.Header().Set("Content-Type", "application/json")
	rw.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(rw).Encode(map[string]any{
		"rpId": host, "challenge": zufaellig(32), "salt": zufaellig(32),
		"user":        map[string]string{"id": b64.EncodeToString([]byte("archiv:" + w.Person)), "name": "Archiv " + w.Person},
		"credentials": creds,
	})
}

// passkeyNeu keeps the passkey the page made after the opening (tuer.go).
func (w *Web) passkeyNeu(rw http.ResponseWriter, r *http.Request) {
	jetzt := w.jetzt()
	e := passkeyEintrag{ID: r.PostFormValue("id"), Name: "Eingerichtet am " + datum(jetzt), Salt: b64lesen(r.PostFormValue("salt")),
		Nonce: b64lesen(r.PostFormValue("nonce")), Wrapped: b64lesen(r.PostFormValue("wrapped")), Am: jetzt}
	if w.Tresor.Stand().Zustand != Offen {
		jsonFehler(rw, http.StatusLocked, saysZu)
	} else if err := w.Passkeys.Hinzufuegen(e); err != nil {
		log.Printf("archiv: passkey speichern: %v", err)
		jsonFehler(rw, http.StatusBadRequest, saysSpeichernFehler)
	} else {
		rw.WriteHeader(http.StatusNoContent)
	}
}

func (w *Web) oeffnenPasskey(rw http.ResponseWriter, r *http.Request) {
	prf := b64lesen(r.PostFormValue("prf"))
	defer nullen(prf)
	pw, err := w.Passkeys.Passwort(r.PostFormValue("id"), prf)
	defer nullen(pw)
	if err != nil {
		time.Sleep(time.Second)
		w.antwort(rw, r, http.StatusForbidden, "", saysPasskeyFalsch)
		return
	}
	switch err := w.Tresor.Oeffnen(r.Context(), pw, w.Freigaben.ausFormular(r)); {
	case err == nil:
		http.Redirect(rw, r, cmp.Or(w.weiterNach(r.PostFormValue("zurueck")), "/tresor?m=offen"), http.StatusSeeOther)
	case errors.Is(err, ErrFalschesPasswort):
		w.antwort(rw, r, http.StatusForbidden, "", saysPasskeyFalsch)
	default:
		log.Printf("archiv: öffnen mit Passkey: %v", schwaerzen(err.Error(), pw))
		w.antwort(rw, r, http.StatusInternalServerError, "", saysOeffnenFehler)
	}
}

func (w *Web) passkeyWeg(rw http.ResponseWriter, r *http.Request) {
	if w.Tresor.Stand().Zustand != Offen {
		w.antwort(rw, r, http.StatusLocked, "", saysZu)
		return
	}
	if err := w.Passkeys.Entfernen(r.PostFormValue("id")); err != nil {
		log.Printf("archiv: passkey entfernen: %v", err)
		w.antwort(rw, r, http.StatusInternalServerError, "", saysSpeichernFehler)
		return
	}
	http.Redirect(rw, r, "/tresor/quellen?m=passkey-weg", http.StatusSeeOther)
}

// passkeyKarte lists the passkeys while open.
func (w *Web) passkeyKarte(b *strings.Builder, qa quelleAuf) {
	l := w.Passkeys.Liste()
	quelleKopf(b, qa, "passkeys", "Öffnen mit Fingerabdruck", map[bool]string{true: "noch nicht eingerichtet", false: anzahl(len(l), "Gerät", "Geräte") + " eingerichtet"}[len(l) == 0])
	if len(l) == 0 {
		b.WriteString(`<p class=k>Schließ das Archiv ab und öffne es mit dem Archiv-Passwort. Danach fragt es dich, ob du den Fingerabdruck einrichten willst.</p>` + quelleEnde)
		return
	}
	for _, e := range l {
		fmt.Fprintf(b, `<form method=post action="/tresor/passkey/weg" class=zeile><input type=hidden name=id value="%s"><span>%s</span>%s</form>`, esc(e.ID), esc(e.Name), knopf("Entfernen", "Entferne …", "k"))
	}
	b.WriteString(`<p class=k>Noch ein Gerät? Öffne das Archiv dort mit dem Archiv-Passwort, dann fragt es dich. Das Passwort bleibt der Weg hinein, wenn das Handy weg ist.</p>` + quelleEnde)
}
