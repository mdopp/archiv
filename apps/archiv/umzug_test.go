package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// umzugHomes is Homes taking the move: signed as version 3, ziel familie.
type umzugHomes struct {
	mu     sync.Mutex
	pakete []uebernahmePaket
}

func (h *umzugHomes) server(t *testing.T) string {
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		defer h.mu.Unlock()
		d := r.PostFormValue("d")
		m := hmac.New(sha256.New, []byte("homes-geheim"))
		m.Write([]byte(uebernahmeVersion + d))
		var p uebernahmePaket
		b, _ := base64.RawURLEncoding.DecodeString(d)
		if r.URL.Path != uebernahmePfad || r.PostFormValue("s") != base64.RawURLEncoding.EncodeToString(m.Sum(nil)) || json.Unmarshal(b, &p) != nil || p.Ziel != "familie" {
			http.Error(rw, `{"ok":false}`, http.StatusUnauthorized)
			return
		}
		h.pakete = append(h.pakete, p)
		rw.Write([]byte(`{"ok":true,"neu":3}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// The move (ADR 0005 §6, decision 5): one tap sends her stated relation,
// the person she made by hand with her relation, and a „verstorben“
// mark; the card then says how many were new and when they go here;
// a month later a round deletes them in the vault, „Weiß ich nicht“ stays.
func TestUmzugNachHomes(t *testing.T) {
	wt, ut, _, innen := eintragenBox(t)
	h := &umzugHomes{}
	wt.w.HomesIntern = h.server(t)
	n := ut.u.Netz()
	fs := n.Fragen()
	if len(fs) < 2 {
		t.Fatalf("questions: %d", len(fs))
	}
	x, y := fs[0].X.ID, fs[0].Y.ID
	if _, err := ut.u.Beantworten(innen, x, y, "freund"); err != nil {
		t.Fatal(err)
	}
	if _, err := ut.u.Beantworten(innen, fs[1].X.ID, fs[1].Y.ID, artWeissNicht); err != nil {
		t.Fatal(err)
	}
	if err := ut.u.Angelegt(innen, func(n *Netz) (map[string]antwort, map[string]handPerson, error) {
		_, a, p, err := n.Anlegen("Hilde Alt", x, "grosseltern")
		return a, p, err
	}); err != nil {
		t.Fatal(err)
	}
	if err := ut.u.Verstorben(innen, y, true); err != nil {
		t.Fatal(err)
	}
	mustBody(t, wt.rufe("GET", "/tresor?tab=fragen", anna, nil).Body.String(), "Antworten nach Homes übernehmen", esc(saysUmzug))
	rec := wt.rufe("POST", umzugPfad, anna, url.Values{})
	if rec.Code != http.StatusSeeOther || len(h.pakete) != 1 {
		t.Fatalf("the move: %d %s, %d packets", rec.Code, rec.Body, len(h.pakete))
	}
	p := h.pakete[0]
	var hand, freund, tot bool
	for _, z := range p.Zeilen {
		hand = hand || z.Art == "grosseltern" && (z.X.Hand != "" || z.Y.Hand != "")
		freund = freund || z.Art == "freund"
	}
	for _, q := range p.Personen {
		tot = tot || q.Tot == "ja" && q.Name == n.knoten[y].Name
		if q.Hand != "" && q.Name == "Hilde Alt" {
			hand = hand && strings.HasPrefix(q.Hand, angelegtPrefix)
		}
	}
	if p.Person != "anna" || !hand || !freund || !tot || len(p.Zeilen) != 2 {
		t.Fatalf("the packet: %+v", p)
	}
	mustBody(t, wt.rufe("GET", "/tresor?tab=fragen&m=umzug", anna, nil).Body.String(), "Nach Homes übernommen: 3 neu.", "Noch einmal senden")

	jetzt := *ut.jetzt
	ut.u.umzugAufraeumen(innen, jetzt.Add(29*24*time.Hour))
	if len(angelegtLaden(innen)) != 1 {
		t.Fatal("deleted before the month")
	}
	ut.u.umzugAufraeumen(innen, jetzt.Add(31*24*time.Hour))
	alle := map[string]antwort{}
	innen.jsonLesen(fachAntworten, &alle)
	if len(angelegtLaden(innen)) != 0 || len(markeLaden(innen, fachVerstorben)) != 0 || len(alle) != 1 || alle[paarKey(fs[1].X.ID, fs[1].Y.ID)].Art != artWeissNicht {
		t.Fatalf("after the month: %v", alle)
	}
	if strings.Contains(wt.rufe("GET", "/tresor?tab=fragen", anna, nil).Body.String(), "id=umzug") {
		t.Error("the card is still there after the deletion")
	}
	wt.tt.Abschliessen(context.Background(), "t")
	if rec := wt.rufe("POST", umzugPfad, anna, url.Values{}); rec.Code == http.StatusSeeOther || len(h.pakete) != 1 {
		t.Fatalf("closed: %d", rec.Code)
	}
}

func mustBody(t *testing.T, body string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(body, w) {
			t.Fatalf("lacks %q:\n%s", w, body)
		}
	}
}
