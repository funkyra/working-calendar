package main

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const sessionLifetime = 7 * 24 * time.Hour

type application struct {
	store  *store
	auth   *auth
	demo   bool
	secure bool
	notify bool
	wake   chan struct{}
	botURL string
	assets http.Handler
}

func (a *application) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/state", a.dashboard)
	mux.HandleFunc("POST /api/login", a.login)
	mux.HandleFunc("POST /api/logout", a.logout)
	mux.HandleFunc("PUT /api/color", a.setColor)
	mux.HandleFunc("PATCH /api/profile", a.setProfile)
	mux.HandleFunc("PUT /api/day/{date}", a.setDay)
	mux.Handle("GET /{$}", a.assets)
	for _, name := range []string{"style.css", "app.js", "icons.svg", "favicon.svg"} {
		mux.Handle("GET /"+name, a.assets)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self'; script-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
			if r.Method != http.MethodGet && r.Header.Get("X-Smena-Request") != "1" {
				fail(w, http.StatusForbidden, "Запрос отклонён.")
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

func respond(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func fail(w http.ResponseWriter, status int, message string) {
	respond(w, status, map[string]string{"error": message})
}

func decode(w http.ResponseWriter, r *http.Request, input any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(input); err != nil || decoder.Decode(new(any)) != io.EOF {
		fail(w, http.StatusBadRequest, "Не удалось прочитать данные.")
		return false
	}
	return true
}

func (a *application) sessionAccount(r *http.Request) accountKey {
	if a.demo {
		current, _ := a.store.person("1")
		return current.key()
	}
	cookie, err := r.Cookie("smena_session")
	if err != nil {
		return accountKey{}
	}
	return a.auth.lookup(a.auth.sessions, cookie.Value, false)
}

func (a *application) session(w http.ResponseWriter, value string, age int) {
	http.SetCookie(w, &http.Cookie{
		Name: "smena_session", Value: value, Path: "/", MaxAge: age,
		HttpOnly: true, Secure: a.secure, SameSite: http.SameSiteLaxMode,
	})
}

func (a *application) dashboard(w http.ResponseWriter, r *http.Request) {
	a.writeDashboard(w, a.sessionAccount(r))
}

func (a *application) writeDashboard(w http.ResponseWriter, key accountKey) {
	me, team, days, ok := a.store.dashboard(key)
	if !ok {
		respond(w, http.StatusUnauthorized, map[string]string{
			"error": "Войдите в календарь.", "botURL": a.botURL,
		})
		return
	}
	respond(w, http.StatusOK, map[string]any{
		"me": me, "team": team, "days": days, "botURL": a.botURL, "demo": a.demo,
	})
}

func (a *application) login(w http.ResponseWriter, r *http.Request) {
	var input struct{ Login, Password, Code string }
	if !decode(w, r, &input) {
		return
	}
	if len(input.Login) > 100 || len(input.Password) > 256 || len(input.Code) > 100 {
		fail(w, http.StatusBadRequest, "Проверьте длину данных.")
		return
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if !a.auth.allowLogin(host) {
		fail(w, http.StatusTooManyRequests, "Слишком много попыток. Попробуйте через несколько минут.")
		return
	}
	var key accountKey
	if input.Code != "" {
		key = a.auth.lookup(a.auth.codes, strings.ToUpper(strings.TrimSpace(input.Code)), true)
	} else {
		login := strings.TrimPrefix(strings.TrimSpace(input.Login), "@")
		person, found := a.store.byLogin(login)
		if verifyPassword(person.Password, input.Password) && found {
			key = person.key()
		}
	}
	if !a.store.matchesAccount(key) {
		fail(w, http.StatusUnauthorized, "Проверьте логин и пароль или запросите новый код в Telegram.")
		return
	}
	a.logoutCookie(r)
	token := a.auth.issue(a.auth.sessions, key, sessionLifetime)
	a.session(w, token, int(sessionLifetime.Seconds()))
	w.WriteHeader(http.StatusNoContent)
}

func (a *application) logoutCookie(r *http.Request) {
	if cookie, err := r.Cookie("smena_session"); err == nil {
		a.auth.lookup(a.auth.sessions, cookie.Value, true)
	}
}

func (a *application) logout(w http.ResponseWriter, r *http.Request) {
	a.logoutCookie(r)
	a.session(w, "", -1)
	w.WriteHeader(http.StatusNoContent)
}

func (a *application) setColor(w http.ResponseWriter, r *http.Request) {
	key := a.sessionAccount(r)
	if !a.store.matchesAccount(key) {
		fail(w, http.StatusUnauthorized, "Войдите в календарь.")
		return
	}
	var input struct{ Color string }
	if !decode(w, r, &input) {
		return
	}
	if !colorPattern.MatchString(input.Color) {
		fail(w, http.StatusBadRequest, "Укажите цвет в формате #RRGGBB.")
		return
	}
	color := strings.ToLower(input.Color)
	if err := a.store.updateProfile(key, nil, &color); err != nil {
		log.Printf("сохранение цвета: %v", err)
		fail(w, http.StatusInternalServerError, "Не удалось сохранить цвет.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *application) setProfile(w http.ResponseWriter, r *http.Request) {
	key := a.sessionAccount(r)
	if !a.store.matchesAccount(key) {
		fail(w, http.StatusUnauthorized, "Войдите в календарь.")
		return
	}
	var input struct{ Name, Color *string }
	if !decode(w, r, &input) {
		return
	}
	if input.Name == nil && input.Color == nil {
		fail(w, http.StatusBadRequest, "Укажите имя или цвет.")
		return
	}
	if input.Name != nil {
		name := strings.TrimSpace(*input.Name)
		if name == "" || utf8.RuneCountInString(name) > 80 || strings.ContainsFunc(name, unicode.IsControl) {
			fail(w, http.StatusBadRequest, "Введите имя длиной от 1 до 80 символов в одну строку.")
			return
		}
		*input.Name = name
	}
	if input.Color != nil {
		if !colorPattern.MatchString(*input.Color) {
			fail(w, http.StatusBadRequest, "Укажите цвет в формате #RRGGBB.")
			return
		}
		*input.Color = strings.ToLower(*input.Color)
	}
	err := a.store.updateProfile(key, input.Name, input.Color)
	switch {
	case errors.Is(err, errPerson):
		fail(w, http.StatusUnauthorized, "Войдите в календарь.")
	case err != nil:
		log.Printf("сохранение профиля: %v", err)
		fail(w, http.StatusInternalServerError, "Не удалось сохранить профиль.")
	default:
		a.writeDashboard(w, key)
	}
}

func (a *application) setDay(w http.ResponseWriter, r *http.Request) {
	key := a.sessionAccount(r)
	if !a.store.matchesAccount(key) {
		fail(w, http.StatusUnauthorized, "Войдите в календарь.")
		return
	}
	date, err := time.Parse(time.DateOnly, r.PathValue("date"))
	if err != nil || date.Year() < 1900 || date.Year() > 9999 {
		fail(w, http.StatusBadRequest, "Проверьте дату.")
		return
	}
	var input struct{ Before, After []string }
	if !decode(w, r, &input) {
		return
	}
	if len(input.Before) != 2 || len(input.After) != 2 {
		fail(w, http.StatusBadRequest, "Укажите обе смены.")
		return
	}
	err = a.store.setDay(date, key.id, day(input.Before), day(input.After), a.notify)
	switch {
	case errors.Is(err, errConflict):
		fail(w, http.StatusConflict, err.Error())
	case errors.Is(err, errPerson):
		fail(w, http.StatusBadRequest, err.Error())
	case err != nil:
		log.Printf("сохранение расписания: %v", err)
		fail(w, http.StatusInternalServerError, "Не удалось сохранить расписание.")
	default:
		if a.notify {
			select {
			case a.wake <- struct{}{}:
			default:
			}
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
