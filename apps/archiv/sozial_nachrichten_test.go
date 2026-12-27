package main

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"filippo.io/age"
)

// Invented people; the shapes are the exports' own.
const fbProfil = `{"profile_v2":{"name":{"full_name":"Anna Beispiel"}}}`

func fbFaden(post ...string) string {
	return `{"participants":[{"name":"J\u00c3\u00bcrgen Muster"},{"name":"Anna Beispiel"}],"title":"J\u00c3\u00bcrgen Muster","messages":[` + strings.Join(post, ",") + `]}`
}

const (
	fbEins = `{"sender_name":"Anna Beispiel","timestamp_ms":1500000001000,"content":"Kommst du?"}`
	fbZwei = `{"sender_name":"J\u00c3\u00bcrgen Muster","timestamp_ms":1500000002000,"content":"Ja, sp\u00c3\u00a4ter"}`
	fbDrei = `{"sender_name":"Anna Beispiel","timestamp_ms":1500000003000,"photos":[{"uri":"x.jpg"}]}`
	liPost = "CONVERSATION ID,CONVERSATION TITLE,FROM,SENDER PROFILE URL,TO,RECIPIENT PROFILE URLS,DATE,SUBJECT,CONTENT,FOLDER\n" +
		`2-abc,,Anna Beispiel,https://x,"Jürgen Muster",https://y,2023-05-04 09:12:44 UTC,,"Hallo Jürgen,` + "\n" + `wie geht's?",INBOX` + "\n" +
		"2-abc,,Jürgen Muster,https://y,Anna Beispiel,https://x,2023-05-04 10:00:00 UTC,,Gut!,INBOX\n" +
		"2-xyz,,Petra Probe,https://z,Anna Beispiel,https://x,2023-06-01 08:00:00 UTC,,Guten Tag,INBOX\n"
)

// postMsgvault keeps what each import was given to read.
type postMsgvault struct {
	mu      sync.Mutex
	befehle []Befehl
	dateien []map[string]string
	code    int
}

func (f *postMsgvault) Run(_ context.Context, b Befehl) (Ausgabe, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.befehle = append(f.befehle, b)
	ds := map[string]string{}
	filepath.WalkDir(b.Args[1], func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			x, _ := os.ReadFile(p)
			rel, _ := filepath.Rel(b.Args[1], p)
			ds[rel] = string(x)
		}
		return nil
	})
	f.dateien = append(f.dateien, ds)
	return Ausgabe{Code: f.code, Text: "Messages: 3 added, 0 updated, 0 skipped"}, nil
}

type postHaus struct {
	t     *testing.T
	id    *age.X25519Identity
	inbox string
	innen Innen
	mv    *postMsgvault
	pb    *Postbote
}

func neuesPostHaus(t *testing.T) *postHaus {
	id, _ := age.GenerateX25519Identity()
	h := &postHaus{t: t, id: id, inbox: t.TempDir(), innen: testInnen(t), mv: &postMsgvault{}}
	os.MkdirAll(h.innen.Arbeit(), 0o700)
	os.WriteFile(h.innen.Identitaet(), []byte(id.String()), 0o600)
	data := t.TempDir()
	h.pb = &Postbote{Post: filepath.Join(data, "briefkasten"), Eingang: &Eingang{Dir: h.inbox}, Schluessel: Schluessel{Dir: filepath.Join(data, "schluessel")},
		Protokoll: LadeProtokoll(filepath.Join(data, "stand.json")), Run: h.mv, Msgvault: "msgvault"}
	return h
}

// teilt is one export shared from the phone and read; whether it left the inbox.
func (h *postHaus) teilt(name string, dateien map[string]string) bool {
	h.t.Helper()
	p := filepath.Join(h.inbox, "sozial", name)
	os.MkdirAll(filepath.Dir(p), 0o700)
	f, _ := os.Create(p)
	w, _ := age.Encrypt(f, h.id.Recipient())
	w.Write(zipMit(h.t, dateien))
	w.Close()
	f.Close()
	h.pb.Eingang.Stabil("sozial")
	h.pb.Runde(context.Background(), h.innen)
	leer(h.t, h.innen.Arbeit(), "the vault's work folder")
	_, err := os.Stat(p)
	return os.IsNotExist(err)
}

func TestFacebooksMessagesAreHandedOverWholeAndOnce(t *testing.T) {
	h := neuesPostHaus(t)
	const faden = "your_facebook_activity/messages/inbox/juergen_1/message_1.json"
	if !h.teilt("a.zip.age", map[string]string{faden: fbFaden(fbDrei, fbZwei), "personal_information/profile_information/profile_information.json": fbProfil}) {
		t.Fatal("the export stayed in the inbox")
	}
	if a := strings.Join(h.mv.befehle[0].Args, " "); !strings.HasPrefix(a, "import-messenger ") || !strings.HasSuffix(a, "--me anna.beispiel@facebook.messenger --no-resume") {
		t.Fatalf("args %q", a)
	}
	// the other half of the split export, the thread archived by now, no profile in it
	h.teilt("b.zip.age", map[string]string{"messages/archived_threads/juergen_1/message_2.json": fbFaden(fbZwei, fbEins)})
	b := h.mv.dateien[1]["messages/inbox/juergen_1/message_1.json"]
	eins, zwei, drei := strings.Index(b, "Kommst du?"), strings.Index(b, "Ja, später"), strings.Index(b, "[Bild]")
	if eins < 0 || zwei < eins || drei < zwei || strings.Count(b, "timestamp_ms") != 3 || !strings.Contains(b, "Jürgen Muster") {
		t.Fatalf("the thread is not whole, once and in order: %s", b)
	}
	ein, _, _ := h.pb.Protokoll.Kopie()
	if e := ein["sozial"]; e.Zahlen.SozialPost != 1 || e.Summe != 3 {
		t.Fatalf("counted %+v", e)
	}
}

func TestLinkedInsMessagesAreMailsOfTheirOwnAccount(t *testing.T) {
	h := neuesPostHaus(t)
	export := map[string]string{"messages.csv": liPost, "Connections.csv": linkedinConnections}
	h.teilt("a.zip.age", export)
	h.teilt("b.zip.age", export)
	if a := h.mv.befehle[0].Args; a[0] != "import-maildir" || a[3] != "anna.beispiel@linkedin.messages" {
		t.Fatalf("args %q", a)
	}
	if len(h.mv.dateien[0]) != 3 {
		t.Fatalf("%d mails", len(h.mv.dateien[0]))
	}
	for name, x := range h.mv.dateien[0] { // msgvault keeps one of each by its bytes
		if h.mv.dateien[1][name] != x {
			t.Fatalf("a second export gives other bytes for %s", name)
		}
		if !strings.Contains(x, "\r\nReferences: <") || !strings.Contains(x, "@linkedin.messages>\r\n") {
			t.Fatalf("mail: %s", x)
		}
	}
	if n := len(sozialLaden(h.innen)); n != 2 {
		t.Fatalf("%d connections beside the messages", n)
	}
}

func TestAnExportThatDoesNotSayWhoIsMe(t *testing.T) {
	h := neuesPostHaus(t)
	if !h.teilt("a.zip.age", map[string]string{"messages/inbox/j_1/message_1.json": fbFaden(fbEins), "connections/friends/your_friends.json": facebookFreundeJSON}) {
		t.Fatal("it stayed")
	}
	_, f, _ := h.pb.Protokoll.Kopie()
	if len(h.mv.befehle) != 0 || f == nil || !strings.Contains(f.Satz, "Profilinformationen") || len(sozialLaden(h.innen)) != 2 {
		t.Fatalf("msgvault asked %d times, said %+v", len(h.mv.befehle), f)
	}
}

func TestAFailedImportOfMessagesIsTriedAgain(t *testing.T) {
	h := neuesPostHaus(t)
	h.mv.code = 1
	if h.teilt("a.zip.age", map[string]string{"messages/inbox/j_1/message_1.json": fbFaden(fbEins), "x/profile_information/profile_information.json": fbProfil}) {
		t.Fatal("an export msgvault did not take must stay")
	}
	if _, err := h.innen.lesen(fachMessenger); err == nil {
		t.Fatal("kept as handed over though it was not")
	}
}

// Against the real msgvault, by hand: ARCHIV_MSGVAULT=<the binary> go test
// -run Echt. CI has only the fake here.
func TestEchtMsgvaultKeepsOneOfEachMessage(t *testing.T) {
	bin := os.Getenv("ARCHIV_MSGVAULT")
	if bin == "" {
		t.Skip("ARCHIV_MSGVAULT is not set")
	}
	h := neuesPostHaus(t)
	h.pb.Run, h.pb.Msgvault = execAusfuehrer{}, bin
	os.MkdirAll(h.innen.Home(), 0o700)
	os.WriteFile(filepath.Join(h.innen.Home(), "config.toml"), []byte("[server]\ndaemon_auto_start = false\napi_port = 18093\nbind_addr = \"127.0.0.1\"\napi_key = \"test\"\n"), 0o600)
	dienst := msgvaultServe(bin, h.innen.Home())
	ctx, halt := context.WithCancel(context.Background())
	fertig := make(chan struct{})
	go func() { defer close(fertig); (execAusfuehrer{}).Run(ctx, dienst) }()
	defer func() { halt(); <-fertig }()
	for range 100 {
		if c, err := net.Dial("tcp", "127.0.0.1:18093"); err == nil {
			c.Close()
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	profil := map[string]string{"messages/inbox/juergen_1/message_1.json": fbFaden(fbDrei, fbZwei), "p/profile_information/profile_information.json": fbProfil}
	li := map[string]string{"messages.csv": liPost, "Profile.csv": "First Name,Last Name\nAnna,Beispiel\n"}
	for i, x := range []map[string]string{profil, {"messages/inbox/juergen_1/message_1.json": fbFaden(fbZwei, fbEins)}, profil, li, li} {
		if !h.teilt(string(rune('a'+i))+".zip.age", x) {
			_, f, _ := h.pb.Protokoll.Kopie()
			t.Fatalf("export %d stayed: %+v", i, f)
		}
	}
	a, err := h.pb.Run.Run(ctx, Befehl{Pfad: bin, Args: []string{"stats"}, Env: dienst.Env})
	t.Log(a.Text)
	if m := regexp.MustCompile(`Messages:\s+(\d+)`).FindStringSubmatch(a.Text); err != nil || m == nil || m[1] != "6" {
		t.Fatalf("want 3 of Facebook and 3 of LinkedIn: %v", err)
	}
	if ein, _, _ := h.pb.Protokoll.Kopie(); ein["sozial"].Summe != 6 {
		t.Fatalf("counted %d new messages", ein["sozial"].Summe)
	}
}
