package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"mime"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// The messages in the social exports (archiv#93, owner 2026-12-25). Both go
// into msgvault, where they are searched beside WhatsApp and Signal:
//
//   - Facebook through msgvault's own import-messenger. It numbers a thread's
//     messages by their place, so an export that holds only part of a thread
//     (Facebook splits a large one over several ZIPs) would overwrite others.
//     Therefore every message ever seen is kept in the vault
//     (nachrichten/messenger.json, it only grows), and a thread is always
//     handed over whole, in one folder name whatever box Facebook has it in.
//   - LinkedIn's messages.csv as mails of an account of its own: msgvault has
//     no import for it and keeps one of each mail by its content.
//
// Pictures and other files stay out, as WhatsApp's do; a message that was
// only one says so.

const (
	facebookKonto = "@facebook.messenger" // msgvault's own domain for Messenger
	linkedinKonto = "@linkedin.messages"
	// sozialSummeMax is how much text of one export is read.
	sozialSummeMax = 512 << 20
)

const saysSozialOhneIch = "Im Export %s stehen Nachrichten, aber nicht, welche davon deine sind. Lade ihn noch einmal herunter und kreuze auch „Profilinformationen“ an."

// sozialNachricht is one message as both exports give it.
type sozialNachricht struct {
	Von  string `json:"v"`
	An   string `json:"-"` // LinkedIn's TO, as it stands in the message's row
	Am   int64  `json:"t"` // milliseconds
	Text string `json:"x"`
}

// faden is one Facebook thread, or one LinkedIn conversation.
type faden struct {
	Titel      string            `json:"titel,omitempty"`
	Teilnehmer []string          `json:"teilnehmer"`
	Post       []sozialNachricht `json:"post"`
}

// messengerDatei is what the vault keeps of Facebook's threads, by folder
// name, and the person's own name there.
type messengerDatei struct {
	Ich    string            `json:"ich"`
	Faeden map[string]*faden `json:"faeden"`
}

var (
	facebookFadenDatei  = regexp.MustCompile(`(?:^|/)messages/(?:inbox|archived_threads|filtered_threads|message_requests|e2ee_cutover)/([^/\\]+)/message_\d+\.json$`)
	messengerFehler     = regexp.MustCompile(`(?m)^\s*Errors:\s+[1-9]`)
	facebookProfilDatei = regexp.MustCompile(`(?:^|/)profile_information/profile_information\.json$`)
)

// sozialExport is what one export holds.
type sozialExport struct {
	quelle string
	leute  []sozialEintrag
	ich    string
	faeden map[string]*faden
}

func (x *sozialExport) dazu(key string, f faden) {
	if x.faeden == nil {
		x.faeden = map[string]*faden{}
	}
	x.faeden[key] = fadenMischen(x.faeden[key], f)
}

func (x *sozialExport) nachrichten() (n int) {
	for _, f := range x.faeden {
		n += len(f.Post)
	}
	return n
}

// fadenMischen is alt with neu: nothing is removed, one of each message,
// the oldest first.
func fadenMischen(alt *faden, neu faden) *faden {
	out := &faden{Titel: neu.Titel, Teilnehmer: slices.Clone(neu.Teilnehmer), Post: slices.Clone(neu.Post)}
	if alt != nil {
		out.Titel = cmp.Or(neu.Titel, alt.Titel)
		out.Teilnehmer = append(out.Teilnehmer, alt.Teilnehmer...)
		out.Post = append(out.Post, alt.Post...)
	}
	slices.Sort(out.Teilnehmer)
	out.Teilnehmer = slices.Compact(out.Teilnehmer)
	slices.SortFunc(out.Post, func(a, b sozialNachricht) int {
		return cmp.Or(cmp.Compare(a.Am, b.Am), cmp.Compare(a.Von, b.Von), cmp.Compare(a.Text, b.Text))
	})
	out.Post = slices.Compact(out.Post)
	return out
}

// facebookFaden reads one message_N.json.
func facebookFaden(b []byte) (faden, error) {
	type name struct {
		Name string `json:"name"`
	}
	type dateien []struct{}
	var d struct {
		Title        string `json:"title"`
		Participants []name `json:"participants"`
		Messages     []struct {
			Von     string    `json:"sender_name"`
			Am      int64     `json:"timestamp_ms"`
			Text    string    `json:"content"`
			Dauer   *int64    `json:"call_duration"`
			Sticker *struct{} `json:"sticker"`
			Bilder  dateien   `json:"photos"`
			Gifs    dateien   `json:"gifs"`
			Videos  dateien   `json:"videos"`
			Ton     dateien   `json:"audio_files"`
			Dateien dateien   `json:"files"`
			Teilt   *struct {
				Link string `json:"link"`
			} `json:"share"`
		} `json:"messages"`
	}
	if json.Unmarshal(b, &d) != nil {
		return faden{}, errSozialFremd
	}
	f := faden{Titel: facebookText(d.Title)}
	for _, p := range d.Participants {
		f.Teilnehmer = append(f.Teilnehmer, facebookText(p.Name))
	}
	for _, m := range d.Messages {
		text := facebookText(m.Text)
		if m.Teilt != nil && m.Teilt.Link != "" && !strings.Contains(text, m.Teilt.Link) {
			text = strings.TrimSpace(text + "\n" + facebookText(m.Teilt.Link))
		}
		for _, x := range []struct {
			da  bool
			was string
		}{{m.Dauer != nil, "[Anruf]"}, {m.Sticker != nil, "[Sticker]"}, {len(m.Bilder)+len(m.Gifs) > 0, "[Bild]"}, {len(m.Videos) > 0, "[Video]"}, {len(m.Ton) > 0, "[Sprachnachricht]"}, {len(m.Dateien) > 0, "[Datei]"}} {
			if text == "" && x.da {
				text = x.was
			}
		}
		if text != "" && m.Am > 0 {
			f.Post = append(f.Post, sozialNachricht{Von: facebookText(m.Von), Am: m.Am, Text: text})
		}
	}
	return f, nil
}

// facebookIch reads the person's name from profile_information.json.
func facebookIch(b []byte) string {
	var d map[string]struct {
		Name struct {
			Ganz string `json:"full_name"`
		} `json:"name"`
	}
	json.Unmarshal(b, &d)
	for _, k := range []string{"profile_v2", "profile"} {
		if n := d[k].Name.Ganz; n != "" {
			return facebookText(n)
		}
	}
	return ""
}

// inAllen is the one name that takes part in every conversation, of at
// least two: the person's own. "" when it is not clear.
func inAllen(fs map[string]*faden) string {
	mal := map[string]int{}
	for _, f := range fs {
		for _, n := range f.Teilnehmer {
			mal[n]++
		}
	}
	ich := ""
	for n, m := range mal {
		if m == len(fs) && m > 1 {
			if ich != "" {
				return ""
			}
			ich = n
		}
	}
	return ich
}

// linkedinPost reads messages.csv: CONVERSATION ID, CONVERSATION TITLE, FROM,
// TO, DATE („2023-05-04 09:12:44 UTC“), SUBJECT, CONTENT; columns by name.
func linkedinPost(b []byte, x *sozialExport) error {
	r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(b, []byte("\ufeff"))))
	r.FieldsPerRecord, r.LazyQuotes = -1, true
	kopf, err := r.Read()
	if err != nil {
		return errSozialFremd
	}
	spalte := map[string]int{}
	for i, k := range kopf {
		spalte[strings.ToUpper(strings.TrimSpace(k))] = i
	}
	for _, k := range []string{"CONVERSATION ID", "FROM", "DATE", "CONTENT"} {
		if _, da := spalte[k]; !da {
			return errSozialFremd
		}
	}
	for {
		z, err := r.Read()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return errSozialFremd
		}
		feld := func(k string) string {
			if i, da := spalte[k]; da && i < len(z) {
				return strings.TrimSpace(z[i])
			}
			return ""
		}
		am, err := time.Parse("2006-01-02 15:04:05 MST", feld("DATE"))
		von := feld("FROM")
		if err != nil || von == "" || feld("CONTENT") == "" || strings.EqualFold(feld("IS MESSAGE DRAFT"), "yes") {
			continue
		}
		x.dazu(feld("CONVERSATION ID"), faden{Teilnehmer: append([]string{von}, namenAus(feld("TO"))...),
			Post: []sozialNachricht{{Von: von, An: feld("TO"), Am: am.UnixMilli(), Text: feld("CONTENT")}}})
	}
}

func namenAus(liste string) (out []string) {
	for _, n := range strings.Split(liste, ",") {
		if n = strings.TrimSpace(n); n != "" {
			out = append(out, n)
		}
	}
	return out
}

// linkedinIch reads the person's name from Profile.csv.
func linkedinIch(b []byte) string {
	r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(b, []byte("\ufeff"))))
	r.FieldsPerRecord, r.LazyQuotes = -1, true
	kopf, _ := r.Read()
	z, _ := r.Read()
	if len(kopf) < 2 || len(z) < 2 || kopf[0] != "First Name" || kopf[1] != "Last Name" {
		return ""
	}
	return strings.TrimSpace(z[0] + " " + z[1])
}

// adresse is a name as msgvault's import-messenger writes it: ASCII
// letters and digits, dots between.
func adresse(name, konto string) string {
	var b strings.Builder
	for _, r := range norm.NFKD.String(name) {
		switch {
		case unicode.Is(unicode.Mn, r):
		case r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r)):
			b.WriteRune(unicode.ToLower(r))
		case !strings.HasSuffix(b.String(), "."):
			b.WriteByte('.')
		}
	}
	s := strings.Trim(b.String(), ".")
	if s == "" {
		h := sha256.Sum256([]byte(name))
		s = "user." + hex.EncodeToString(h[:4])
	}
	return s + konto
}

// sozialPost hands the export's messages to msgvault and says how many are
// new. The plaintext lies in the vault's work folder only while it runs.
func (p *Postbote) sozialPost(ctx context.Context, innen Innen, x sozialExport) (int, error) {
	if x.nachrichten() == 0 {
		return 0, nil
	}
	o, err := innen.importOrdner()
	if err != nil {
		return 0, err
	}
	dir := filepath.Join(o.arbeit, "sozial-post-"+zufall())
	defer os.RemoveAll(dir)
	if x.quelle == "linkedin" {
		return p.linkedinAblegen(ctx, o.home, dir, x)
	}
	return p.messengerAblegen(ctx, innen, o.home, dir, x)
}

func (p *Postbote) messengerAblegen(ctx context.Context, innen Innen, home, dir string, x sozialExport) (int, error) {
	var alt messengerDatei
	if b, err := innen.lesen(fachMessenger); err == nil {
		if err := json.Unmarshal(b, &alt); err != nil {
			return 0, fmt.Errorf("%s: %w", fachMessenger.name, err) // never begun anew over what is there
		}
	}
	if alt.Faeden == nil {
		alt.Faeden = map[string]*faden{}
	}
	neu := 0
	for k, f := range x.faeden {
		vorher := 0
		if a := alt.Faeden[k]; a != nil {
			vorher = len(a.Post)
		}
		alt.Faeden[k] = fadenMischen(alt.Faeden[k], *f)
		neu += len(alt.Faeden[k].Post) - vorher
	}
	alt.Ich = cmp.Or(alt.Ich, x.ich, inAllen(alt.Faeden)) // the first stays: it names msgvault's account
	if alt.Ich == "" {
		return 0, errSozialOhneIch
	}
	for k := range x.faeden {
		if err := messengerSchreiben(filepath.Join(dir, "messages", "inbox", k), alt.Faeden[k]); err != nil {
			return 0, err
		}
	}
	text, err := p.msgvaultLauf(ctx, msgvaultImportMessenger(p.Msgvault, home, dir, adresse(alt.Ich, facebookKonto)))
	if err != nil {
		return 0, err
	}
	if messengerFehler.MatchString(text) { // it exits 0 though a message was not kept
		return 0, fmt.Errorf("msgvault import-messenger: %s", fehlerzeilen(text))
	}
	return neu, innen.jsonSchreiben(fachMessenger, alt) // last: a failed import counts them again next time
}

// messengerSchreiben writes f as Facebook's own file.
func messengerSchreiben(dir string, f *faden) error {
	leute, post := []map[string]string{}, []map[string]any{}
	for _, n := range f.Teilnehmer {
		leute = append(leute, map[string]string{"name": n})
	}
	for _, m := range f.Post {
		post = append(post, map[string]any{"sender_name": m.Von, "timestamp_ms": m.Am, "content": m.Text, "type": "Generic"})
	}
	b, err := json.Marshal(map[string]any{"title": f.Titel, "participants": leute, "messages": post})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "message_1.json"), b, 0o600)
}

func (p *Postbote) linkedinAblegen(ctx context.Context, home, dir string, x sozialExport) (int, error) {
	ich := cmp.Or(x.ich, inAllen(x.faeden))
	if ich == "" {
		return 0, errSozialOhneIch
	}
	if err := maildirAnlegen(dir); err != nil {
		return 0, err
	}
	for _, k := range slices.Sorted(maps.Keys(x.faeden)) {
		for _, m := range x.faeden[k].Post {
			b := linkedinMail(k, m)
			h := sha256.Sum256(b)
			if err := os.WriteFile(filepath.Join(dir, "cur", hex.EncodeToString(h[:])+":2,S"), b, 0o600); err != nil {
				return 0, err
			}
		}
	}
	text, err := p.msgvaultLauf(ctx, msgvaultImportMaildir(p.Msgvault, home, dir, adresse(ich, linkedinKonto)))
	if err != nil {
		return 0, err
	}
	neu := 0
	if m := mailsImportiert.FindStringSubmatch(text); m != nil {
		neu, _ = strconv.Atoi(m[1])
	}
	return neu, nil
}

// linkedinMail is one message as a mail, the same bytes at every export:
// only what stands in its own row goes in, never who joined the conversation later.
func linkedinMail(unterhaltung string, m sozialNachricht) []byte {
	kurz := func(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:12]) }
	leute := func(ns ...string) string {
		var out []string
		for _, n := range ns {
			out = append(out, mime.BEncoding.Encode("utf-8", n)+" <"+adresse(n, linkedinKonto)+">")
		}
		return strings.Join(out, ",\r\n ")
	}
	an := namenAus(m.An)
	var b bytes.Buffer
	fmt.Fprintf(&b, "From: %s\r\n", leute(m.Von))
	if len(an) > 0 {
		fmt.Fprintf(&b, "To: %s\r\n", leute(an...))
	}
	wurzel := "<" + kurz(unterhaltung) + linkedinKonto + ">"
	fmt.Fprintf(&b, "Date: %s\r\nSubject: %s\r\nMessage-ID: <%s%s>\r\nIn-Reply-To: %s\r\nReferences: %s\r\n", time.UnixMilli(m.Am).UTC().Format(time.RFC1123Z),
		mime.BEncoding.Encode("utf-8", "LinkedIn-Nachricht von "+m.Von),
		kurz(unterhaltung+"|"+strconv.FormatInt(m.Am, 10)+"|"+m.Von+"|"+m.Text), linkedinKonto, wurzel, wurzel)
	b.WriteString("MIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n\r\n")
	text := base64.StdEncoding.EncodeToString([]byte(m.Text))
	for len(text) > 76 {
		b.WriteString(text[:76] + "\r\n")
		text = text[76:]
	}
	b.WriteString(text + "\r\n")
	return b.Bytes()
}

// msgvaultLauf runs one import and gives what it said.
func (p *Postbote) msgvaultLauf(ctx context.Context, c Befehl) (string, error) {
	a, err := p.Run.Run(ctx, c)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err == nil && a.Code != 0 {
		err = fmt.Errorf("msgvault %s Code %d: %s", c.Args[0], a.Code, fehlerzeilen(a.Text))
	}
	return a.Text, err
}
