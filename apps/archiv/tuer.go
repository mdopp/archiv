package main

import (
	"cmp"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// The closed page: one button, „Mit Fingerabdruck öffnen“, once a passkey
// is there, the password folded behind it; and after the opening the page
// one wanted.

// weiterNach is where an opening leads: a Homes page (zurueckNach), or a
// page of this archive; "" for anything else.
func (w *Web) weiterNach(z string) string {
	if u, err := url.Parse(z); err == nil && u.Scheme == "" && u.Host == "" && strings.HasPrefix(z, "/") && !strings.HasPrefix(u.Path, "//") && !strings.Contains(z, `\`) {
		return u.String()
	}
	return w.zurueckNach(z)
}

// zurTuer sends a page of the closed archive to the door, which leads back to it.
func zurTuer(rw http.ResponseWriter, r *http.Request) {
	ziel := "/tresor"
	if r.Method == http.MethodGet {
		ziel += "?zurueck=" + url.QueryEscape(r.URL.RequestURI())
	}
	http.Redirect(rw, r, ziel, http.StatusSeeOther)
}

func (w *Web) tuer(b *strings.Builder, r *http.Request, fehler string) {
	b.WriteString(`<section class=karte id=tuer><h2>Abgeschlossen</h2><div class=flaeche>`)
	frei, fragt := w.freigabenWahl()
	weiter := w.weiterNach(r.FormValue("zurueck")) // from Homes' „Archiv öffnen“ (homes ADR 0005 §8), zurTuer, or the form that failed
	if weiter == "" && r.URL.Query().Get("tab") != "" {
		weiter = r.URL.RequestURI()
	}
	zurueck := `<input type=hidden name=zurueck value="` + esc(weiter) + `">`
	if fragt {
		b.WriteString(frei)
	}
	fokus, klasse, vor, nach := " autofocus", "voll", "", ""
	if len(w.Passkeys.Liste()) > 0 {
		fokus, klasse, vor, nach = "", "", `<details id=passwort-weg`+offenWenn(fehler != "")+`><summary>Mit dem Archiv-Passwort öffnen</summary>`, `</details>`
		b.WriteString(`<form method=post action="/tresor/oeffnen-passkey" id=mit-passkey hidden><input type=hidden name=id><input type=hidden name=prf>` + zurueck + knopf("Mit Fingerabdruck öffnen", "Öffne das Archiv …", "voll") + `</form>`)
	}
	fmt.Fprintf(b, `%s<form method=post action="/tresor/oeffnen" class=feld id=mit-passwort>
<input name=konto autocomplete=username value="%s" hidden>
<label>Archiv-Passwort<input type=password name=passwort autocomplete=current-password required%s></label>
%s%s</form>%s`, vor, esc("Archiv "+w.Person), fokus, zurueck, knopf("Archiv öffnen", "Öffne das Archiv …", klasse), nach)
	if !fragt {
		b.WriteString(frei)
	}
	fmt.Fprintf(b, `</div></section><section class=karte id=angebot data-weiter="%s" hidden><h2>Dein Archiv ist offen</h2><div class=flaeche><h3>Nächstes Mal mit Fingerabdruck?</h3>
<p>Dann musst du das Archiv-Passwort hier nicht mehr eintippen. Es bleibt gültig, falls dein Handy einmal weg ist.</p><p id=angebot-fehler class="meldung fehler" role=alert hidden></p>
<div class=knoepfe><button type=button class=voll id=angebot-ja>Ja, einrichten</button><button type=button class=leise id=angebot-nein>Nicht jetzt</button></div></div></section>`, esc(cmp.Or(weiter, "/tresor?m=offen")))
}

const saysBremse = "Das Archiv-Passwort war mehrmals falsch. Warte %s, dann geht es wieder. Mit Fingerabdruck öffnest du sofort, wenn du ihn eingerichtet hast."

// bremse slows guessing the archive password: after the fifth wrong one in
// a row the next try waits a minute, then two, four, eight, at most
// fifteen. mu is held through a try, so tries at once count too. A passkey
// is not slowed: its secret cannot be guessed, and it is the way in then.
type bremse struct {
	mu     sync.Mutex
	falsch int
	bis    time.Time
}

func (b *bremse) war(richtig bool, jetzt time.Time) {
	if b.falsch++; richtig {
		b.falsch = 0
	} else if b.falsch >= 5 {
		b.bis = jetzt.Add(min(15*time.Minute, time.Minute<<min(b.falsch-5, 4)))
	}
}

// richtlinie is the pages' Content-Security-Policy: only their own scripts
// (by hash) run, nothing loads from or goes elsewhere, nobody frames them.
var richtlinie = func() string {
	hashes := ""
	for _, m := range regexp.MustCompile(`(?s)<script>(.*?)</script>`).FindAllStringSubmatch(skript+tuerSkript+bauSkript+telSkript, -1) {
		h := sha256.Sum256([]byte(m[1]))
		hashes += " 'sha256-" + base64.StdEncoding.EncodeToString(h[:]) + "'"
	}
	return "default-src 'none'; script-src" + hashes + "; style-src 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; base-uri 'none'; frame-ancestors 'none'"
}()

// formularziel is where the main page's forms may lead: here, and to Homes.
func (w *Web) formularziel() string {
	return "form-action 'self' " + strings.TrimSuffix(strings.Replace(w.PublicURL, "//archiv.", "//www.", 1), "/")
}

// tuerSkript: the passkey (passkey.go) opens with one tap. An opening with
// the password posts in the background, so that this page can still offer
// the fingerprint: it wraps the password that just opened the vault itself
// (HKDF and AES-GCM as passkeySchluessel) and sends only the result. „Nicht
// jetzt“ holds for 30 days on this device, or until she opens the card.
const tuerSkript = `<script>
document.addEventListener('DOMContentLoaded',function(){
var el=function(i){return document.getElementById(i)},pw=el('mit-passwort'),mp=el('mit-passkey'),weg=el('passwort-weg'),karte=el('q-passkeys'),kann=!!(window.PublicKeyCredential&&window.fetch&&window.crypto&&crypto.subtle);
function ruhe(t){try{if(t===undefined)return +localStorage.getItem('fingerabdruck-ruht')>Date.now();localStorage.setItem('fingerabdruck-ruht',t)}catch(e){}}
if(karte)karte.addEventListener('toggle',function(){ruhe(0)});
if(!pw)return;if(!kann){if(weg)weg.open=true;return}if(mp)mp.hidden=false;
if(PublicKeyCredential.getClientCapabilities)PublicKeyCredential.getClientCapabilities().then(function(c){if(c['extension:prf']===false)kann=false},function(){});
function ab(s){s=s.replace(/-/g,'+').replace(/_/g,'/');while(s.length%4)s+='=';return Uint8Array.from(atob(s),function(c){return c.charCodeAt(0)})}
function b64(buf){return btoa(String.fromCharCode.apply(null,new Uint8Array(buf))).replace(/\+/g,'-').replace(/\//g,'_').replace(/=+$/,'')}
function text(s){return new TextEncoder().encode(s)}
function laeuft(f){var b=f.querySelector('button');b.dataset.text=b.textContent;b.textContent=b.dataset.laeuft;b.disabled=true;document.body.dataset.wartet=1}
function sag(f,t){var p=f.parentNode.querySelector('.tuer-fehler'),b=f.querySelector('button');if(!p){p=document.createElement('p');p.className='meldung fehler tuer-fehler';p.setAttribute('role','alert');f.before(p)}p.textContent=t;b.textContent=b.dataset.text;b.disabled=false;delete document.body.dataset.wartet}
function optionen(){return fetch('/tresor/passkey/optionen',{cache:'no-store'}).then(function(r){return r.json()})}
function geheimnis(c){var p=c.getClientExtensionResults().prf;return p&&p.results&&p.results.first}
function fragen(o,ids,prf){return navigator.credentials.get({publicKey:{rpId:o.rpId,challenge:ab(o.challenge),allowCredentials:ids.map(function(i){return {type:'public-key',id:ab(i)}}),userVerification:'required',extensions:{prf:prf}}})}
if(mp)mp.addEventListener('submit',function(e){e.preventDefault();e.stopPropagation();laeuft(mp);
optionen().then(function(o){var by={};o.credentials.forEach(function(c){by[c.id]={first:ab(c.salt)}});return fragen(o,Object.keys(by),{evalByCredential:by})}).then(function(a){
mp.elements.namedItem('id').value=a.id;mp.elements.namedItem('prf').value=b64(geheimnis(a));[].forEach.call(document.querySelectorAll('[form=mit-passwort]'),function(i){if(i.type==='checkbox'&&!i.checked)return;var h=document.createElement('input');h.type='hidden';h.name=i.name;h.value=i.value;mp.appendChild(h)});mp.submit()
}).catch(function(){weg.open=true;sag(mp,'Das hat nicht geklappt. Versuch es noch einmal, oder nimm dein Archiv-Passwort.')})});
pw.addEventListener('submit',function(e){if(!kann||ruhe())return;e.preventDefault();e.stopPropagation();var wort=pw.passwort.value,daten=new URLSearchParams(new FormData(pw));laeuft(pw);
fetch(pw.action,{method:'POST',body:daten,redirect:'manual'}).then(function(r){if(r.type==='opaqueredirect'){pw.reset();anbieten(wort);return}
return r.text().then(function(t){var f=new DOMParser().parseFromString(t,'text/html').querySelector('.meldung.fehler');sag(pw,f.textContent);pw.passwort.select()})}).catch(function(){pw.submit()})});
function anbieten(wort){var a=el('angebot'),ja=el('angebot-ja'),nein=el('angebot-nein'),fehler=el('angebot-fehler');function los(z){wort='';location.assign(z||a.dataset.weiter)}
[].forEach.call(a.parentNode.children,function(k){k.hidden=k!==a&&!k.matches('.oben')});nein.onclick=function(){if(nein.className==='leise')ruhe(Date.now()+30*864e5);los()};
ja.onclick=function(){var o,id;ja.disabled=true;ja.textContent='Richte ein …';fehler.hidden=true;
optionen().then(function(x){o=x;return navigator.credentials.create({publicKey:{rp:{id:o.rpId,name:'Archiv'},user:{id:ab(o.user.id),name:o.user.name,displayName:o.user.name},challenge:ab(o.challenge),pubKeyCredParams:[{type:'public-key',alg:-7},{type:'public-key',alg:-257}],excludeCredentials:(o.credentials||[]).map(function(c){return {type:'public-key',id:ab(c.id)}}),authenticatorSelection:{residentKey:'required',userVerification:'required'},extensions:{prf:{eval:{first:ab(o.salt)}}}}})
}).then(function(c){id=c.id;var g=geheimnis(c),p=c.getClientExtensionResults().prf;return g||!p||!p.enabled?g:fragen(o,[id],{eval:{first:ab(o.salt)}}).then(geheimnis)
}).then(function(g){if(!g)throw {name:'prf'};return crypto.subtle.importKey('raw',g,'HKDF',false,['deriveKey'])
}).then(function(k){return crypto.subtle.deriveKey({name:'HKDF',hash:'SHA-256',salt:ab(o.salt),info:text('archiv-tresor-v1 '+id)},k,{name:'AES-GCM',length:256},false,['encrypt'])
}).then(function(k){var n=crypto.getRandomValues(new Uint8Array(12));return crypto.subtle.encrypt({name:'AES-GCM',iv:n,additionalData:text(id)},k,text(wort)).then(function(w){return fetch('/tresor/passkey/neu',{method:'POST',body:new URLSearchParams({id:id,salt:o.salt,nonce:b64(n),wrapped:b64(w)})})})
}).then(function(r){if(!r.ok)throw r;los(a.dataset.weiter==='/tresor?m=offen'?'/tresor?m=passkey-neu':'')
}).catch(function(x){var ende=x.name==='prf'||(x.name||'').indexOf('InvalidState')===0;fehler.hidden=false;ja.disabled=false;ja.textContent='Noch einmal';if(ende){ja.hidden=true;nein.className='voll';nein.textContent='Weiter zum Archiv'}if(x.name==='prf')ruhe(Date.now()+365*864e5);
fehler.textContent=x.name==='prf'?'` + saysPasskeyKannNicht + `':ende?'Auf diesem Gerät ist der Fingerabdruck schon eingerichtet.':'Das hat nicht geklappt. Versuch es noch einmal, oder geh weiter ohne.'})}}
});
</script>`
