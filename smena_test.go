package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

type fakeTelegram struct {
	messages map[int64][]string
	blocked  map[int64]bool
}

func (f *fakeTelegram) RoundTrip(r *http.Request) (*http.Response, error) {
	if !strings.HasSuffix(r.URL.Path, "/sendMessage") {
		return nil, fmt.Errorf("unexpected Telegram request: %s", r.URL.Path)
	}
	var message struct {
		ChatID int64  `json:"chat_id"`
		Text   string `json:"text"`
	}
	if err := json.NewDecoder(r.Body).Decode(&message); err != nil {
		return nil, err
	}
	if f.blocked[message.ChatID] {
		return &http.Response{StatusCode: http.StatusForbidden, Body: io.NopCloser(strings.NewReader(`{"ok":false,"error_code":403}`))}, nil
	}
	f.messages[message.ChatID] = append(f.messages[message.ChatID], message.Text)
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":true}`))}, nil
}

func TestRegistrationAndShiftChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data", "smena.json")
	s, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	web, err := fs.Sub(assets, "web")
	if err != nil {
		t.Fatal(err)
	}
	a := &application{
		store: s, auth: newAuth(), notify: true, wake: make(chan struct{}, 1),
		assets: http.FileServer(http.FS(web)),
	}
	owners, err := telegramIDs("100, 101, 100")
	if err != nil || len(owners) != 2 || !owners[100] || !owners[101] {
		t.Fatal("owner list was not parsed or deduplicated")
	}
	fake := &fakeTelegram{messages: make(map[int64][]string), blocked: make(map[int64]bool)}
	bot := &telegram{baseURL: "https://telegram.invalid", owners: owners, admins: map[int64]bool{100: true, 101: true, 200: true},
		client: &http.Client{Transport: fake}, store: s, auth: a.auth}
	say := func(id int64, username, name, command string) {
		t.Helper()
		var msg telegramMessage
		msg.From = contact{ID: id, Username: username, FirstName: name}
		msg.Chat.ID = id
		msg.Chat.Type = "private"
		msg.Text = command
		bot.handleMessage(context.Background(), msg)
	}
	say(301, "anna", "Анна", "/start")
	say(302, "elena", "Елена", "/start")
	say(303, "", "Мария", "/start")
	say(301, "anna", "Анна", "/register 302")
	if len(fake.messages[100]) != 0 {
		t.Fatal("non-admin registered a user")
	}
	say(200, "admin", "Админ", "/register @ANNA")
	say(101, "owner2", "Владелец", "/register 302")
	fake.blocked[101] = true
	say(200, "admin", "Админ", "/register 303")

	ownerMessages := fake.messages[100]
	if len(ownerMessages) != 3 || !strings.Contains(ownerMessages[0], "Логин: anna\n") || !strings.Contains(ownerMessages[2], "Логин: tg303\n") {
		t.Fatal("owner did not receive expected credentials")
	}
	secondOwnerMessages := fake.messages[101]
	if len(secondOwnerMessages) != 2 || secondOwnerMessages[0] != ownerMessages[0] || secondOwnerMessages[1] != ownerMessages[1] {
		t.Fatal("owners did not receive matching credentials")
	}
	adminMessages := fake.messages[200]
	if !strings.Contains(adminMessages[len(adminMessages)-1], "1 из 2") {
		t.Fatal("admin was not told about partial delivery")
	}
	for _, m := range fake.messages[200] {
		if strings.Contains(m, "Пароль:") {
			t.Fatal("credentials were sent to another admin")
		}
	}
	_, password, _ := strings.Cut(ownerMessages[0], "Пароль: ")
	say(301, "anna", "Анна", "/login")
	code := strings.Split(fake.messages[301][len(fake.messages[301])-1], "\n")[1]

	handler := a.routes()
	request := func(method, path, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("X-Smena-Request", "1")
		for _, cookie := range cookies {
			req.AddCookie(cookie)
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		return res
	}
	check := func(res *httptest.ResponseRecorder, status int) {
		t.Helper()
		if res.Code != status {
			t.Fatalf("status = %d, want %d, body = %s", res.Code, status, res.Body)
		}
	}

	for _, asset := range []string{"/", "/app.js", "/style.css", "/icons.svg", "/favicon.svg"} {
		check(request("GET", asset, ""), 200)
	}
	check(request("GET", "/api/state", ""), 401)
	login := request("POST", "/api/login", `{"login":"@ANNA","password":`+strconv.Quote(password)+`}`)
	check(login, 204)
	session := login.Result().Cookies()[0]
	check(request("POST", "/api/login", `{"code":`+strconv.Quote(code)+`}`), 204)
	check(request("POST", "/api/login", `{"code":`+strconv.Quote(code)+`}`), 401)
	check(request("PUT", "/api/day/2026-12-17", `{"before":["",""],"after":["302","303"]}`, session), 204)
	check(request("PUT", "/api/day/2026-12-17", `{"before":["302","303"],"after":["301","302"]}`, session), 204)
	check(request("PUT", "/api/day/2026-12-17", `{"before":["302","303"],"after":["",""]}`, session), 409)
	check(request("PUT", "/api/color", `{"color":"#3D5671"}`, session), 204)
	check(request("PATCH", "/api/profile", `{"name":"Чужое имя"}`), 401)
	check(request("PATCH", "/api/profile", `{"name":"   ","color":"#112233"}`, session), 400)
	if p, ok := s.person("301"); !ok || p.Color != "#3d5671" || p.sitePerson().Name != "Анна" {
		t.Fatal("an invalid profile update changed the account")
	}
	check(request("PATCH", "/api/profile", `{"name":`+strconv.Quote(strings.Repeat("Я", 81))+`}`, session), 400)
	profile := request("PATCH", "/api/profile", `{"name":"  Нюра Иванова  ","color":"#2854AB"}`, session)
	check(profile, 200)
	var dashboard struct {
		Me   Person
		Team []Person
	}
	if err := json.Unmarshal(profile.Body.Bytes(), &dashboard); err != nil {
		t.Fatal(err)
	}
	wantProfile := Person{ID: "301", Name: "Нюра Иванова", Login: "anna", Color: "#2854ab"}
	if dashboard.Me != wantProfile || len(dashboard.Team) != 3 || dashboard.Team[2] != wantProfile {
		t.Fatalf("updated profile not reflected in dashboard: %+v", dashboard)
	}

	reloaded, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	p, ok := reloaded.person("301")
	if !ok || p.sitePerson() != wantProfile || p.Name != "Анна" || p.Password == password || !verifyPassword(p.Password, password) {
		t.Fatal("stored profile or password hash is incorrect")
	}
	_, _, days, ok := reloaded.dashboard(p.key())
	if !ok || days["2026-12-17"] != (day{"301", "302"}) {
		t.Fatal("schedule was not recovered from file")
	}
	queued := reloaded.dueNotifications(time.Now())
	if len(queued) != 4 {
		t.Fatalf("notifications = %d, want 4", len(queued))
	}
	var swap notification
	for _, n := range queued {
		if n.UserID == "302" && strings.Contains(n.Text, "Смена 2") {
			swap = n
		}
	}
	for _, want := range []string{"Пользователь Анна", "17.12.2026", "Смена 1: вас заменяет Анна", "Смена 2: вас назначили"} {
		if !strings.Contains(swap.Text, want) {
			t.Errorf("replacement message missing %q", want)
		}
	}
	if err := bot.send(context.Background(), 302, swap.Text); err != nil {
		t.Fatal(err)
	}
	if err := reloaded.finishNotification(swap.ID, true, 0); err != nil {
		t.Fatal(err)
	}
	if len(reloaded.dueNotifications(time.Now())) != 3 || fake.messages[302][len(fake.messages[302])-1] != swap.Text {
		t.Fatal("notification did not reach Telegram transport or stayed queued")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(password)) || bytes.Contains(raw, []byte(code)) {
		t.Fatal("plaintext credentials were written to storage")
	}

	say(302, "elena", "Елена", "/login")
	elenaCode := strings.Split(fake.messages[302][len(fake.messages[302])-1], "\n")[1]
	elenaLogin := request("POST", "/api/login", `{"code":`+strconv.Quote(elenaCode)+`}`)
	check(elenaLogin, 204)
	elenaSession := elenaLogin.Result().Cookies()[0]
	say(302, "elena", "Елена", "/login")
	unusedCode := strings.Split(fake.messages[302][len(fake.messages[302])-1], "\n")[1]

	say(301, "anna", "Анна", "/remove 302")
	check(request("GET", "/api/state", "", elenaSession), 200)
	s.path = t.TempDir() // Renaming the data file over a directory fails.
	say(200, "admin", "Админ", "/remove 302")
	s.path = path
	check(request("GET", "/api/state", "", elenaSession), 200)
	_, _, days, _ = s.dashboard(p.key())
	if days["2026-12-17"] != (day{"301", "302"}) || len(s.dueNotifications(time.Now())) != 4 {
		t.Fatal("failed removal changed the schedule or notification queue")
	}

	say(200, "admin", "Админ", "/remove @ELENA")
	check(request("GET", "/api/state", "", elenaSession), 401)
	check(request("GET", "/api/state", "", session), 200)
	removed, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := removed.person("302"); ok {
		t.Fatal("removed account is still on disk")
	}
	_, _, days, _ = removed.dashboard(p.key())
	if days["2026-12-17"] != (day{"301", ""}) {
		t.Fatal("removal did not free the user's shift while keeping the other shift")
	}
	remaining := removed.dueNotifications(time.Now())
	if len(remaining) != 2 || remaining[0].UserID != "303" || remaining[1].UserID != "303" {
		t.Fatalf("unexpected notifications after removal: %+v", remaining)
	}

	say(200, "admin", "Админ", "/register 302")
	if _, ok := s.person("302"); !ok {
		t.Fatal("removed participant could not be registered again")
	}
	check(request("GET", "/api/state", "", elenaSession), 401)
	check(request("POST", "/api/login", `{"code":`+strconv.Quote(unusedCode)+`}`), 401)
	say(200, "admin", "Админ", "/remove 302")
	if _, ok := s.person("302"); ok {
		t.Fatal("removing by Telegram ID did not delete the account")
	}
	check(request("POST", "/api/logout", "", session), 204)
	check(request("GET", "/api/state", "", session), 401)
}
