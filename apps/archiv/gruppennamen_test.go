package main

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// The model may only take words away (or spell out a shortened one).
func TestNamenWache(t *testing.T) {
	for _, c := range []struct {
		name, titel string
		ok          bool
	}{
		{"Kita Sonnenschein", "🌞 Kita Sonnenschein 2023/24 🌞", true},
		{"Kita Sonnenschein Eltern", "🌞 Kita Sonnenschein 2023/24 🌞", false},
		{"Familie Berg", "Fam. Berg 👨‍👩‍👧", true},
		{"Kitaeltern", "Kita", false},
		{"Skat", "Skatrunde", false},
		{"", "🎉🎉", true},
		{"<b>Chor</b>", "<b>Chor</b>", false},
		{strings.Repeat("Lang ", 9), strings.Repeat("Lang ", 9), false},
		{"Fußball", "Fußball E2 '19", true},
	} {
		if got := namenWache(c.name, c.titel); got != c.ok {
			t.Errorf("%q from %q: %v", c.name, c.titel, got)
		}
	}
	if _, ok := namenAntwortLesen(`{"namen":[{"i":1,"name":"A"},{"i":1,"name":"B"}]}`, 2); ok {
		t.Error("an i twice was read")
	}
	if _, ok := namenAntwortLesen(`{"namen":[{"i":3,"name":"A"}]}`, 2); ok {
		t.Error("an i outside the request was read")
	}
}

// The titles go to the box's model with their member count and nothing
// else, the lease asked first; an answer that adds a word or is unsure is
// the rule's name, a sure one the suggestion („Vorschlag des Modells
// deiner Box“); no title is sent twice. Taken or refused (503): the rule's
// names show and a later round asks again. No model: no request.
func TestGruppennamenModell(t *testing.T) {
	wt, homes := telBox(t, nil)
	innen := wt.w.P.Telefonbuch
	wt.w.Umfeld.gruppennamenRunde(t.Context(), innen) // no model: nothing
	mo, modell := neuesModell(t)
	mo.lease = "ready" // a window stands: nothing is asked
	wt.w.Umfeld.Modell = modell
	wt.w.Umfeld.gruppennamenRunde(t.Context(), innen)
	if len(mo.gefragt()) != 0 {
		t.Fatal("asked while a lease holds the card")
	}
	mo.lease, mo.status = "none", http.StatusServiceUnavailable
	wt.w.Umfeld.gruppennamenRunde(t.Context(), innen)
	if page := wt.rufe("GET", telefonbuchTabPfad, anna, nil).Body.String(); !strings.Contains(page, "<b>Fußball E2</b>") {
		t.Fatalf("no rule's name while the model is taken:\n%s", page)
	}
	mo.mu.Lock()
	mo.status, mo.anfragen = http.StatusOK, nil
	mo.antwort = func(frage string) string {
		var fs []map[string]any
		json.Unmarshal([]byte(frage), &fs)
		var out []map[string]any
		for _, f := range fs {
			name, sicher := map[string]string{"🌞 Kita Sonnenschein 2023/24 🌞": "Kita Sonnenschein Eltern", "Fußball E2 '19": "Fußball", "Klasse 3b": "Klasse"}[f["titel"].(string)], 0.9
			if strings.HasPrefix(name, "Klasse") {
				sicher = 0.5
			}
			out = append(out, map[string]any{"i": f["i"], "name": name, "sicher": sicher})
		}
		b, _ := json.Marshal(map[string]any{"namen": out})
		return string(b)
	}
	mo.mu.Unlock()
	wt.w.Umfeld.gruppennamenRunde(t.Context(), innen)
	fragen := mo.gefragt()
	if len(fragen) != 1 {
		t.Fatalf("%d requests", len(fragen))
	}
	var fs []map[string]any
	if err := json.Unmarshal([]byte(fragen[0]), &fs); err != nil || len(fs) != 3 {
		t.Fatalf("the request: %s", fragen[0])
	}
	for _, f := range fs {
		var keys []string
		for k := range f {
			keys = append(keys, k)
		}
		if slices.Sort(keys); !slices.Equal(keys, []string{"i", "mitglieder", "titel"}) {
			t.Fatalf("fields beyond title and count: %s", fragen[0])
		}
	}
	mo.mu.Lock()
	b, _ := json.Marshal(mo.anfragen)
	mo.mu.Unlock()
	for _, geheim := range []string{"Lena", "Thomas", "Paul", "0172", "privat/", "Nur ich", `"1"`} {
		if strings.Contains(string(b), geheim) {
			t.Errorf("the request carries %q", geheim)
		}
	}
	page := wt.rufe("GET", telefonbuchTabPfad, anna, nil).Body.String()
	for _, want := range []string{"<b>Fußball</b>", "„Fußball E2 &#39;19“ · Vorschlag des Modells deiner Box", "<b>Kita Sonnenschein</b>", "<b>Klasse 3b</b>"} {
		if !strings.Contains(page, want) {
			t.Fatalf("%q missing:\n%s", want, page)
		}
	}
	wt.w.Umfeld.gruppennamenRunde(t.Context(), innen)
	if len(mo.gefragt()) != 1 || len(homes.genommen()) != 0 {
		t.Fatal("a title sent twice, or something to Homes")
	}
}
