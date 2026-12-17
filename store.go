package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

type Person struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Login string `json:"login"`
	Color string `json:"color"`
}

type account struct {
	Person
	Password    string `json:"password_hash"`
	DisplayName string `json:"display_name,omitempty"`
}

func (a account) key() accountKey {
	return accountKey{id: a.ID, passwordHash: a.Password}
}

func (a account) sitePerson() Person {
	p := a.Person
	if a.DisplayName != "" {
		p.Name = a.DisplayName
	}
	return p
}

type contact struct {
	ID        int64  `json:"id"`
	Username  string `json:"username"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
}

func (c contact) name() string {
	if name := strings.TrimSpace(c.FirstName + " " + c.LastName); name != "" {
		return name
	}
	return c.Username
}

type day [2]string

type notification struct {
	ID       string    `json:"id"`
	UserID   string    `json:"user_id"`
	Text     string    `json:"text"`
	Attempts int       `json:"attempts"`
	NextTry  time.Time `json:"next_try"`
}

type state struct {
	Accounts      map[string]account `json:"accounts"`
	Contacts      map[string]contact `json:"contacts"`
	Days          map[string]day     `json:"days"`
	Notifications []notification     `json:"notifications"`
}

type store struct {
	mu   sync.Mutex
	path string
	data state
}

func openStore(path string) (*store, error) {
	s := &store{path: path, data: state{
		Accounts: make(map[string]account), Contacts: make(map[string]contact), Days: make(map[string]day),
	}}
	if path == "" {
		return s, nil
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, s.saveLocked()
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &s.data); err != nil {
		return nil, err
	}
	if s.data.Accounts == nil || s.data.Contacts == nil || s.data.Days == nil {
		return nil, errors.New("в файле данных отсутствуют обязательные разделы")
	}
	return s, nil
}

func (s *store) saveLocked() error {
	if s.path == "" {
		return nil
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".smena-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	enc := json.NewEncoder(file)
	enc.SetIndent("", "  ")
	if err = enc.Encode(s.data); err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), s.path)
}

func (s *store) person(id string) (account, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.data.Accounts[id]
	return a, ok
}

func (s *store) matchesAccount(key accountKey) bool {
	a, ok := s.person(key.id)
	return ok && a.key() == key
}

func (s *store) byLogin(login string) (account, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.data.Accounts {
		if strings.EqualFold(a.Login, login) {
			return a, true
		}
	}
	return account{}, false
}

func (s *store) rememberContact(id string, c contact) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	previous, found := s.data.Contacts[id]
	if found && previous == c {
		return nil
	}
	s.data.Contacts[id] = c
	if err := s.saveLocked(); err != nil {
		if found {
			s.data.Contacts[id] = previous
		} else {
			delete(s.data.Contacts, id)
		}
		return err
	}
	return nil
}

func (s *store) findContact(identifier string) (contact, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.data.Contacts[identifier]; ok {
		return c, true
	}
	nick := strings.TrimPrefix(identifier, "@")
	var match contact
	for _, c := range s.data.Contacts {
		if c.Username != "" && strings.EqualFold(c.Username, nick) {
			if match.ID != 0 {
				return contact{}, false
			}
			match = c
		}
	}
	return match, match.ID != 0
}

var palette = []string{"#ce407d", "#8d62cf", "#4d9b77", "#c47339", "#4f82c2", "#bd635e", "#8a833a"}
var colorPattern = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

var (
	errConflict = errors.New("Расписание уже изменилось. Проверьте новые назначения и повторите.")
	errPerson   = errors.New("Участник не найден.")
	errExists   = errors.New("Этот участник уже зарегистрирован.")
	errLogin    = errors.New("Такой логин уже используется. Можно зарегистрировать участника по Telegram ID после смены его ника.")
)

func (s *store) register(c contact, passwordHash string) (Person, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := fmt.Sprint(c.ID)
	if _, ok := s.data.Accounts[id]; ok {
		return Person{}, errExists
	}
	login := c.Username
	if login == "" {
		login = "tg" + id
	}
	for _, existing := range s.data.Accounts {
		if strings.EqualFold(existing.Login, login) {
			return Person{}, errLogin
		}
	}
	name := c.name()
	if name == "" {
		name = login
	}
	p := Person{ID: id, Name: name, Login: login, Color: palette[len(s.data.Accounts)%len(palette)]}
	s.data.Accounts[id] = account{Person: p, Password: passwordHash}
	if err := s.saveLocked(); err != nil {
		delete(s.data.Accounts, id)
		return Person{}, err
	}
	return p, nil
}

func (s *store) removeRegistration(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.data.Accounts[id]
	for _, assignment := range s.data.Days {
		if slices.Contains(assignment[:], id) {
			return errors.New("у участника уже есть смены")
		}
	}
	delete(s.data.Accounts, id)
	if err := s.saveLocked(); err != nil {
		s.data.Accounts[id] = a
		return err
	}
	return nil
}

func (s *store) removeAccount(id string) (Person, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.data.Accounts[id]
	if !ok {
		return Person{}, errPerson
	}

	previous := s.data
	s.data.Accounts = maps.Clone(previous.Accounts)
	delete(s.data.Accounts, id)
	s.data.Days = maps.Clone(previous.Days)
	for date, assignment := range previous.Days {
		if !slices.Contains(assignment[:], id) {
			continue
		}
		for slot, assignee := range assignment {
			if assignee == id {
				assignment[slot] = ""
			}
		}
		if assignment == (day{}) {
			delete(s.data.Days, date)
		} else {
			s.data.Days[date] = assignment
		}
	}
	s.data.Notifications = slices.DeleteFunc(slices.Clone(previous.Notifications), func(n notification) bool {
		return n.UserID == id
	})
	if err := s.saveLocked(); err != nil {
		s.data = previous
		return Person{}, err
	}
	return a.Person, nil
}

func (s *store) dashboard(key accountKey) (Person, []Person, map[string]day, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.data.Accounts[key.id]
	if !ok || current.key() != key {
		return Person{}, nil, nil, false
	}
	team := make([]Person, 0, len(s.data.Accounts))
	for _, a := range s.data.Accounts {
		team = append(team, a.sitePerson())
	}
	slices.SortFunc(team, func(a, b Person) int {
		if byName := strings.Compare(a.Name, b.Name); byName != 0 {
			return byName
		}
		return strings.Compare(a.ID, b.ID)
	})
	days := make(map[string]day, len(s.data.Days))
	for date, assignment := range s.data.Days {
		days[date] = assignment
	}
	return current.sitePerson(), team, days, true
}

func (s *store) updateProfile(key accountKey, name, color *string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.data.Accounts[key.id]
	if !ok || a.key() != key {
		return errPerson
	}
	previous := a
	if name != nil {
		a.DisplayName = *name
	}
	if color != nil {
		a.Color = *color
	}
	s.data.Accounts[key.id] = a
	if err := s.saveLocked(); err != nil {
		s.data.Accounts[key.id] = previous
		return err
	}
	return nil
}

func (s *store) setDay(date time.Time, actor string, before, after day, notify bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := date.Format(time.DateOnly)
	current := s.data.Days[key]
	if current != before {
		return errConflict
	}
	if current == after {
		return nil
	}
	editor, ok := s.data.Accounts[actor]
	if !ok {
		return errPerson
	}
	for _, id := range after {
		if _, ok := s.data.Accounts[id]; id != "" && !ok {
			return errPerson
		}
	}

	queued := len(s.data.Notifications)
	if notify {
		changes := make(map[string][]string)
		for index, id := range after {
			old := current[index]
			if id == old {
				continue
			}
			if old != "" && old != actor {
				note := fmt.Sprintf("Смена %d: вас сняли со смены", index+1)
				if id != "" {
					note = fmt.Sprintf("Смена %d: вас заменяет %s", index+1, s.data.Accounts[id].Name)
				}
				changes[old] = append(changes[old], note+".")
			}
			if id != "" && id != actor {
				changes[id] = append(changes[id], fmt.Sprintf("Смена %d: вас назначили на смену.", index+1))
			}
		}
		for id, notes := range changes {
			message := fmt.Sprintf("Пользователь %s изменил ваше расписание.\nДата: %s\n%s",
				editor.Name, date.Format("02.01.2006"), strings.Join(notes, "\n"))
			s.data.Notifications = append(s.data.Notifications, notification{
				ID: randomToken(), UserID: id, Text: message,
			})
		}
	}
	if after == (day{}) {
		delete(s.data.Days, key)
	} else {
		s.data.Days[key] = after
	}
	if err := s.saveLocked(); err != nil {
		if current == (day{}) {
			delete(s.data.Days, key)
		} else {
			s.data.Days[key] = current
		}
		s.data.Notifications = s.data.Notifications[:queued]
		return err
	}
	return nil
}

func (s *store) dueNotifications(now time.Time) []notification {
	s.mu.Lock()
	defer s.mu.Unlock()
	var due []notification
	for _, n := range s.data.Notifications {
		if !n.NextTry.After(now) {
			due = append(due, n)
		}
	}
	return due
}

func (s *store) notificationPending(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.ContainsFunc(s.data.Notifications, func(n notification) bool {
		return n.ID == id
	})
}

func (s *store) finishNotification(id string, sent bool, retryAfter time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, n := range s.data.Notifications {
		if n.ID != id {
			continue
		}
		previous := slices.Clone(s.data.Notifications)
		if sent {
			s.data.Notifications = slices.Delete(s.data.Notifications, i, i+1)
		} else {
			n.Attempts++
			delay := time.Minute * time.Duration(1<<min(n.Attempts-1, 8))
			n.NextTry = time.Now().Add(max(delay, retryAfter))
			s.data.Notifications[i] = n
		}
		if err := s.saveLocked(); err != nil {
			s.data.Notifications = previous
			return err
		}
		break
	}
	return nil
}
