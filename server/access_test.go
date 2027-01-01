package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func protected(t *testing.T) *server {
	file := filepath.Join(t.TempDir(), "settings.json")
	s := &server{settingsFile: file, settings: loadSettings(file), channels: map[string]*channel{}, viewers: map[string]*viewer{}, system: &systemSampler{}}
	next := s.settings
	next.Access = "Studio 7"
	if err := s.apply(next); err != nil {
		t.Fatal(err)
	}
	return s
}

func ask(s *server, method, path, remote, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.RemoteAddr = remote + ":5000"
	r.Header.Set("Content-Type", "application/json")
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, r)
	return w
}

func TestCodeProtectsEverything(t *testing.T) {
	s := protected(t)
	for _, request := range [][2]string{{"GET", "/api/sources"}, {"POST", "/api/offer"}, {"GET", "/api/session/x"}, {"DELETE", "/api/session/x"}, {"POST", "/api/session/x/audio"}} {
		if w := ask(s, request[0], request[1], "10.9.9.9", "{}"); w.Code != http.StatusUnauthorized {
			t.Errorf("%s %s: %d without the code", request[0], request[1], w.Code)
		}
	}
	if w := ask(s, "GET", "/", "10.9.9.9", ""); w.Code != http.StatusOK {
		t.Errorf("start page: %d", w.Code)
	}
	if w := ask(s, "GET", "/api/session/x", "127.0.0.1", ""); w.Code != http.StatusNotFound {
		t.Errorf("this PC needs a code: %d", w.Code)
	}
}

func TestLoginLastsUntilTheCodeChanges(t *testing.T) {
	s := protected(t)
	w := ask(s, "POST", "/api/login", "10.9.9.9", `{"code":" Studio 7 "}`)
	cookies := w.Result().Cookies()
	if w.Code != http.StatusOK || len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].MaxAge != 90*24*3600 {
		t.Fatalf("login: %d %v", w.Code, cookies)
	}
	in := func(s *server) bool {
		return ask(s, "GET", "/api/session/x", "10.9.9.9", "", cookies[0]).Code == http.StatusNotFound
	}
	if !in(s) {
		t.Fatal("cookie not accepted")
	}
	restarted := &server{settings: loadSettings(s.settingsFile)}
	if !in(restarted) {
		t.Fatal("cookie lost with a restart")
	}
	for _, code := range []string{"other code", "Studio 7"} { // also when the old code comes back
		next := s.settings
		next.Access = code
		if err := s.apply(next); err != nil {
			t.Fatal(err)
		}
		if in(s) {
			t.Fatalf("old cookie still valid with %q", code)
		}
	}
}

func TestTokenExpires(t *testing.T) {
	s := settings{Access: "1234", AccessKey: newAccessKey()}
	now := time.Now()
	token := accessToken(s, now)
	if !validToken(s, token, now.AddDate(0, 0, 89)) || validToken(s, token, now.AddDate(0, 0, 91)) {
		t.Fatal("wrong lifetime")
	}
	_, signature, _ := strings.Cut(token, ".")
	if validToken(s, "99999999999."+signature, now) || validToken(s, "", now) {
		t.Fatal("forged token accepted")
	}
}

func TestFiveWrongCodesLockForFiveMinutes(t *testing.T) {
	s := protected(t)
	for i := 1; i <= 5; i++ {
		want := http.StatusForbidden
		if i == 5 {
			want = http.StatusTooManyRequests
		}
		if w := ask(s, "POST", "/api/login", "10.9.9.9", `{"code":"nope"}`); w.Code != want {
			t.Fatalf("try %d: %d %s", i, w.Code, w.Body)
		}
	}
	if w := ask(s, "POST", "/api/login", "10.9.9.9", `{"code":"Studio 7"}`); w.Code != http.StatusTooManyRequests {
		t.Fatalf("right code while locked: %d", w.Code)
	}
	if w := ask(s, "POST", "/api/login", "10.9.9.8", `{"code":"Studio 7"}`); w.Code != http.StatusOK {
		t.Fatalf("another device is locked too: %d", w.Code)
	}
	var l loginLimit
	now := time.Now()
	for range 5 {
		l.attempt("a", false, now)
	}
	if ok, _, _ := l.attempt("a", true, now.Add(5*time.Minute-time.Second)); ok {
		t.Fatal("open before five minutes")
	}
	if ok, _, _ := l.attempt("a", true, now.Add(5*time.Minute)); !ok {
		t.Fatal("still locked after five minutes")
	}
}

func TestSetupOnlyOnLocalhost(t *testing.T) {
	s := protected(t)
	cookie := ask(s, "POST", "/api/login", "10.9.9.9", `{"code":"Studio 7"}`).Result().Cookies()[0]
	check := func(state string) {
		remotes := append([]string{"10.9.9.9"}, localAddresses()...) // the PC's own network address counts as the network
		for _, remote := range remotes {
			if w := ask(s, "GET", "/setup", remote, "", cookie); w.Code != http.StatusSeeOther {
				t.Errorf("%s: setup page from %s: %d", state, remote, w.Code)
			}
			for _, request := range [][2]string{{"GET", "/api/setup"}, {"POST", "/api/setup"}, {"POST", "/api/firewall"}, {"POST", "/api/update"}} {
				w := ask(s, request[0], request[1], remote, `{"codec":"h265"}`, cookie)
				if w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "Studio") {
					t.Errorf("%s: %s %s from %s: %d", state, request[0], request[1], remote, w.Code)
				}
			}
		}
		if s.settings.Codec != "h264" {
			t.Errorf("%s: setting changed from the network", state)
		}
		if w := ask(s, "GET", "/setup", "127.0.0.1", ""); w.Code != http.StatusOK {
			t.Errorf("%s: setup page on this PC: %d", state, w.Code)
		}
	}
	check("with code")
	key := s.settings.AccessKey
	if w := ask(s, "POST", "/api/setup", "127.0.0.1", `{"access_key":"known"}`); w.Code != http.StatusOK || s.settings.AccessKey != key {
		t.Errorf("key changed by a request (%d)", w.Code)
	}
	if w := ask(s, "POST", "/api/setup", "127.0.0.1", `{"access":""}`); w.Code != http.StatusOK || s.settings.Access != "" {
		t.Errorf("code not removed on this PC: %d", w.Code)
	}
	check("without code")
}

func TestAccessCodeRules(t *testing.T) {
	for code, want := range map[string]bool{"": true, "1234": true, "Büro 2026": true, "123": false, " 1234": false,
		"12\n34": false, strings.Repeat("x", 32): true, strings.Repeat("x", 33): false} {
		if validAccess(code) != want {
			t.Errorf("%q: %v", code, !want)
		}
	}
}
