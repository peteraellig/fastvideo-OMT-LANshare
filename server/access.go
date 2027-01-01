package main

// Shared access code. Empty = open to everyone in the local network. A device enters the code once and gets a
// signed cookie; the key behind it is replaced with every new code, which signs all devices out.

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	accessCookie = "fvb_access"
	accessDays   = 90
	accessTries  = 5
	accessLock   = 5 * time.Minute
)

func validAccess(code string) bool {
	if code == "" {
		return true
	}
	n := utf8.RuneCountInString(code)
	return n >= 4 && n <= 32 && utf8.ValidString(code) && code == strings.TrimSpace(code) &&
		!strings.ContainsFunc(code, func(r rune) bool { return !unicode.IsPrint(r) })
}

func newAccessKey() string {
	key := make([]byte, 32)
	rand.Read(key)
	return hex.EncodeToString(key)
}

func accessSignature(s settings, expires string) string {
	mac := hmac.New(sha256.New, []byte(s.AccessKey))
	io.WriteString(mac, expires+"|"+s.Access)
	return hex.EncodeToString(mac.Sum(nil))
}

func accessToken(s settings, now time.Time) string {
	expires := strconv.FormatInt(now.AddDate(0, 0, accessDays).Unix(), 10)
	return expires + "." + accessSignature(s, expires)
}

func validToken(s settings, token string, now time.Time) bool {
	expires, signature, ok := strings.Cut(token, ".")
	if !ok || s.AccessKey == "" || !hmac.Equal([]byte(signature), []byte(accessSignature(s, expires))) {
		return false
	}
	until, err := strconv.ParseInt(expires, 10, 64)
	return err == nil && now.Unix() < until
}

// allowed: no code is set, the request comes from this PC over localhost, or the device has signed in.
func (s *server) allowed(r *http.Request) bool {
	s.mu.Lock()
	current := s.settings
	s.mu.Unlock()
	if current.Access == "" || onThisPC(r) {
		return true
	}
	for _, cookie := range r.CookiesNamed(accessCookie) {
		if validToken(current, cookie.Value, time.Now()) {
			return true
		}
	}
	return false
}

// localOnly: setup page, settings, firewall and update.
func localOnly(path string) bool {
	for _, area := range []string{"/setup", "/api/setup", "/api/firewall", "/api/update"} {
		if path == area || strings.HasPrefix(path, area+"/") {
			return true
		}
	}
	return false
}

// guard keeps the setup on this PC (localhost), with or without an access code. A device without the code reaches
// only the start page, its files and the sign-in.
func (s *server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if localOnly(r.URL.Path) && !onThisPC(r) {
			if r.URL.Path == "/setup" {
				http.Redirect(w, r, "/", http.StatusSeeOther)
				return
			}
			http.Error(w, "The settings are only available on the PC itself (localhost)", http.StatusForbidden)
			return
		}
		open := r.URL.Path == "/" || strings.HasPrefix(r.URL.Path, "/static/") || r.URL.Path == "/api/login"
		if !open && !s.allowed(r) {
			http.Error(w, "Access code needed", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// loginLimit counts the wrong codes per device address.
type loginLimit struct {
	mu    sync.Mutex
	tries map[string]*loginTries
}

type loginTries struct {
	wrong int
	until time.Time // the count is dropped then; with accessTries wrong codes the device is locked until then
}

// attempt checks one code. wait > 0: locked, the code was not looked at; otherwise left is the number of tries left.
func (l *loginLimit) attempt(host string, correct bool, now time.Time) (ok bool, left int, wait time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for key, t := range l.tries {
		if !now.Before(t.until) {
			delete(l.tries, key)
		}
	}
	t := l.tries[host]
	if t != nil && t.wrong >= accessTries {
		return false, 0, t.until.Sub(now)
	}
	if correct {
		delete(l.tries, host)
		return true, 0, 0
	}
	if t == nil {
		t = &loginTries{}
		if l.tries == nil {
			l.tries = map[string]*loginTries{}
		}
		l.tries[host] = t
	}
	t.wrong++
	t.until = now.Add(accessLock)
	if t.wrong >= accessTries {
		return false, 0, accessLock
	}
	return false, accessTries - t.wrong, 0
}

func (l *loginLimit) reset() {
	l.mu.Lock()
	l.tries = nil
	l.mu.Unlock()
}

func (s *server) login(w http.ResponseWriter, r *http.Request) {
	var request struct{ Code string }
	// JSON only, so that a foreign web page cannot post a form here.
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") ||
		json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&request) != nil {
		http.Error(w, "Invalid request", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	current := s.settings
	s.mu.Unlock()
	if current.Access == "" {
		writeJSON(w, struct{}{})
		return
	}
	given, want := sha256.Sum256([]byte(strings.TrimSpace(request.Code))), sha256.Sum256([]byte(current.Access))
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	ok, left, wait := s.logins.attempt(host, subtle.ConstantTimeCompare(given[:], want[:]) == 1, time.Now())
	if wait > 0 {
		log.Printf("Access from %s locked for %s: too many wrong codes", host, wait.Round(time.Second))
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		minutes := int((wait + time.Minute - 1) / time.Minute)
		unit := "minutes"
		if minutes == 1 {
			unit = "minute"
		}
		http.Error(w, fmt.Sprintf("Too many wrong codes. Try again in %d %s.", minutes, unit), http.StatusTooManyRequests)
		return
	}
	if !ok {
		log.Printf("Wrong access code from %s", host)
		tries := "tries"
		if left == 1 {
			tries = "try"
		}
		http.Error(w, fmt.Sprintf("Wrong code, %d %s left.", left, tries), http.StatusForbidden)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: accessCookie, Value: accessToken(current, time.Now()), Path: "/",
		MaxAge: accessDays * 24 * 3600, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	writeJSON(w, struct{}{})
}
