package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mdopp/archiv/apps/archiv/tresor"
)

// Who added whom and who sent which contact card (owner 2026-11-29,
// „Fürs Telefonbuch“ phase 2): msgvault skips WhatsApp's system messages
// and contact cards and never reads Signal's shared contacts. While an
// import has the decrypted database in the vault's work folder anyway,
// the archive reads them with sqlite3 (read only, immutable: no journal
// beside it) into the vault (nachrichten/ereignisse.json, area
// Nachrichten): the kind, the numbers of who sent or added and of whom,
// a group's title, when. The output goes to a file in the work folder,
// removed at once; the database is removed by the import on every path.
// A failure changes nothing of the import and is logged without a number.
// Only „Fürs Telefonbuch“ reads them, for „Kennengelernt über“; only the
// suggestion's name leaves the vault, at her tap.
//
// UNVERIFIED (no real msgstore or Signal backup is pinned in a fixture):
//   - WhatsApp: the tables message, message_system (action_type),
//     message_system_chat_participant, message_vcard, chat, jid are the
//     Android schema as community parsers read it; action_type 12
//     („added“) is from those parsers and the only code used. Other codes
//     (20, joined by link, …) are ignored; a member known only by a lid:
//     JID is left out, never matched by digits.
//   - Signal: message.shared_contacts (JSON with phoneNumbers[].number),
//     message.from_recipient_id and recipient.e164, as Signal-Android's
//     MessageTable has them since 2023; an older backup's query fails and
//     is ignored. Signal's group updates (who added whom) are a protobuf
//     body and are not read.

const (
	ereignisKarte = "karte" // Von sent the person a card of Wen
	ereignisDazu  = "dazu"  // Von added Wen to the group Gruppe
)

var fachEreignisse = Fach{tresor.Nachrichten, "nachrichten/ereignisse.json"}

type kennEreignis struct {
	Art    string    `json:"a"`
	Von    string    `json:"v"`
	Wen    []string  `json:"w"`
	Gruppe string    `json:"g,omitempty"`
	Am     time.Time `json:"am"`
}

// The statements, one row per event: art, id (stable across backups), am
// (ms since 1970), von, gruppe, wen (a vCard, Signal's JSON, or a number).
const (
	whatsappEreignisseSQL = `SELECT 'karte' AS art, m.key_id AS id, m.timestamp AS am, COALESCE(sj.user, cj.user) AS von, '' AS gruppe, v.vcard AS wen
FROM message_vcard v JOIN message m ON m._id = v.message_row_id JOIN chat c ON c._id = m.chat_row_id JOIN jid cj ON cj._id = c.jid_row_id
LEFT JOIN jid sj ON sj._id = m.sender_jid_row_id AND sj.server = 's.whatsapp.net'
WHERE m.from_me = 0 AND (sj._id IS NOT NULL OR cj.server = 's.whatsapp.net')
UNION ALL
SELECT 'dazu', m.key_id || ':' || pj.user, m.timestamp, sj.user, COALESCE(c.subject, ''), pj.user
FROM message m JOIN message_system s ON s.message_row_id = m._id JOIN message_system_chat_participant p ON p.message_row_id = m._id
JOIN jid pj ON pj._id = p.user_jid_row_id AND pj.server = 's.whatsapp.net' JOIN chat c ON c._id = m.chat_row_id
JOIN jid sj ON sj._id = m.sender_jid_row_id AND sj.server = 's.whatsapp.net'
WHERE m.message_type = 7 AND s.action_type = 12 AND m.from_me = 0;`
	signalEreignisseSQL = `SELECT 'karte' AS art, CAST(m._id AS TEXT) || ':' || m.date_sent AS id, m.date_sent AS am, r.e164 AS von, '' AS gruppe, m.shared_contacts AS wen
FROM message m JOIN recipient r ON r._id = m.from_recipient_id
WHERE COALESCE(m.shared_contacts, '') <> '' AND COALESCE(r.e164, '') <> '';`
)

// ereignisseAus reads the events of db (quelle whatsapp or signal) with
// sqlite3, its output in a file of arbeit removed at once; by key.
func ereignisseAus(ctx context.Context, run Ausfuehrer, arbeit, db, quelle string) (map[string]kennEreignis, error) {
	aus := filepath.Join(arbeit, "ereignisse-"+zufall()+".json")
	defer os.Remove(aus)
	sql := map[string]string{"whatsapp": whatsappEreignisseSQL, "signal": signalEreignisseSQL}[quelle]
	a, err := run.Run(ctx, sqliteLesen(db, aus, sql))
	if err == nil && a.Code != 0 {
		err = fmt.Errorf("sqlite3 Code %d: %s", a.Code, fehlerzeilen(a.Text))
	}
	if err != nil {
		return nil, err
	}
	b, _ := os.ReadFile(aus)
	var zeilen []struct {
		Art, ID, Von, Gruppe, Wen string
		Am                        json.Number
	}
	if len(strings.TrimSpace(string(b))) > 0 {
		if err := json.Unmarshal(b, &zeilen); err != nil {
			return nil, fmt.Errorf("sqlite3: %v", err)
		}
	}
	out := map[string]kennEreignis{}
	for _, z := range zeilen {
		ms, _ := strconv.ParseInt(z.Am.String(), 10, 64)
		e := kennEreignis{Art: z.Art, Von: z.Von, Gruppe: z.Gruppe, Am: time.UnixMilli(ms).UTC()}
		switch {
		case z.Art == ereignisDazu:
			e.Wen = []string{z.Wen}
		case quelle == "signal":
			e.Wen = signalNummern(z.Wen)
		default:
			e.Wen = vcardNummern(z.Wen)
		}
		if z.ID != "" && z.Von != "" && len(e.Wen) > 0 {
			out[quelle+":"+z.ID] = e
		}
	}
	return out, nil
}

// vcardNummern are a vCard's TEL numbers (WhatsApp writes waid= beside them).
func vcardNummern(v string) (out []string) {
	for _, z := range entfalten([]byte(v)) {
		if zl := vcardZeileLesen(z); zl.name == "TEL" && strings.TrimSpace(zl.wert) != "" {
			out = append(out, strings.TrimPrefix(strings.TrimSpace(zl.wert), "tel:"))
		}
	}
	return out
}

// signalNummern are the numbers of Signal's shared contacts (JSON).
func signalNummern(j string) (out []string) {
	type karte struct {
		PhoneNumbers []struct {
			Number string `json:"number"`
		} `json:"phoneNumbers"`
	}
	var ks []karte
	if json.Unmarshal([]byte(j), &ks) != nil { // one contact, not a list
		var k karte
		json.Unmarshal([]byte(j), &k)
		ks = []karte{k}
	}
	for _, k := range ks {
		for _, n := range k.PhoneNumbers {
			if n.Number != "" {
				out = append(out, n.Number)
			}
		}
	}
	return out
}

// ereignisseLesen reads db's events into the vault while it is decrypted
// in the work folder; telefon is the person's own number (a card she sent
// herself is none). Failing changes nothing of the import.
func (p *Postbote) ereignisseLesen(ctx context.Context, innen Innen, arbeit, db, quelle, telefon string) {
	neu, err := ereignisseAus(ctx, p.Run, arbeit, db, quelle)
	alle := map[string]kennEreignis{}
	if err == nil {
		innen.jsonLesen(fachEreignisse, &alle)
		for k, e := range neu {
			if !gleicheEndziffern(e.Von, telefon) {
				alle[k] = e
			}
		}
		err = innen.jsonSchreiben(fachEreignisse, alle)
	}
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("archiv: %s: Kennengelernt über nicht gelesen: %v", quelle, err)
		}
		return
	}
	log.Printf("archiv: %s: %d Hinweise fürs Telefonbuch gelesen", quelle, len(neu))
}

// ereignisseLaden are the events, the oldest first; none without the grant.
func ereignisseLaden(innen Innen) (out []kennEreignis) {
	alle := map[string]kennEreignis{}
	if innen.darf(tresor.Nachrichten, tresor.Lesen) {
		innen.jsonLesen(fachEreignisse, &alle)
	}
	for _, e := range alle {
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b kennEreignis) int { return a.Am.Compare(b.Am) })
	return out
}

// ereignisWerkzeug is `archiv ereignisse whatsapp|signal <db>`: it reads
// db as an import does and prints how many of each kind, no number.
// integration.sh runs it against databases it makes in the image.
func ereignisWerkzeug(args []string) int {
	if len(args) != 2 {
		fmt.Println("usage: archiv ereignisse whatsapp|signal <db>")
		return 2
	}
	es, err := ereignisseAus(context.Background(), execAusfuehrer{}, os.TempDir(), args[1], args[0])
	if err != nil {
		fmt.Println(err)
		return 1
	}
	je := map[string]int{}
	for _, e := range es {
		je[e.Art] += len(e.Wen)
	}
	fmt.Printf("karte=%d dazu=%d\n", je[ereignisKarte], je[ereignisDazu])
	return 0
}
