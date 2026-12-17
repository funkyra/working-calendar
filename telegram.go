package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type telegram struct {
	baseURL string
	owners  map[int64]bool
	admins  map[int64]bool
	client  *http.Client
	store   *store
	auth    *auth
}

type telegramError struct {
	Code       int
	RetryAfter int
}

func (e *telegramError) Error() string { return fmt.Sprintf("Telegram API: код %d", e.Code) }

type telegramMessage struct {
	From contact `json:"from"`
	Chat struct {
		ID   int64  `json:"id"`
		Type string `json:"type"`
	} `json:"chat"`
	Text string `json:"text"`
}

type telegramUpdate struct {
	ID      int64           `json:"update_id"`
	Message telegramMessage `json:"message"`
}

func (b *telegram) call(ctx context.Context, method string, params any, result any) error {
	body, err := json.Marshal(params)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.baseURL+"/"+method, bytes.NewReader(body))
	if err != nil {
		return errors.New("не удалось создать запрос к Telegram")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.client.Do(req)
	if err != nil {
		// The transport error may contain the bot token in the URL.
		return fmt.Errorf("Telegram: сетевой сбой запроса %s", method)
	}
	defer resp.Body.Close()

	var envelope struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
		Code   int             `json:"error_code"`
		Params struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&envelope); err != nil {
		return fmt.Errorf("Telegram: некорректный ответ на %s (HTTP %d)", method, resp.StatusCode)
	}
	if !envelope.OK || resp.StatusCode != http.StatusOK {
		return &telegramError{Code: max(envelope.Code, resp.StatusCode), RetryAfter: envelope.Params.RetryAfter}
	}
	if result != nil {
		if err := json.Unmarshal(envelope.Result, result); err != nil {
			return fmt.Errorf("Telegram: некорректные данные ответа на %s", method)
		}
	}
	return nil
}

func (b *telegram) send(ctx context.Context, id int64, message string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return b.call(ctx, "sendMessage", map[string]any{"chat_id": id, "text": message}, nil)
}

func (b *telegram) poll(ctx context.Context) {
	var offset int64
	for ctx.Err() == nil {
		var updates []telegramUpdate
		err := b.call(ctx, "getUpdates", map[string]any{
			"offset": offset, "timeout": 25, "allowed_updates": []string{"message"},
		}, &updates)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("опрос Telegram: %v", err)
			delay := 5 * time.Second
			var apiError *telegramError
			if errors.As(err, &apiError) {
				delay = max(delay, time.Duration(apiError.RetryAfter)*time.Second)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
			continue
		}
		for _, update := range updates {
			if ctx.Err() != nil {
				return
			}
			b.handleMessage(ctx, update.Message)
			offset = update.ID + 1
		}
	}
}

func (b *telegram) handleMessage(ctx context.Context, msg telegramMessage) {
	if msg.Chat.Type != "private" || msg.From.ID <= 0 || msg.Chat.ID != msg.From.ID {
		return
	}
	id := strconv.FormatInt(msg.From.ID, 10)
	if err := b.store.rememberContact(id, msg.From); err != nil {
		log.Printf("сохранение контакта: %v", err)
		return
	}
	fields := strings.Fields(msg.Text)
	if len(fields) == 0 {
		return
	}
	cmd, _, _ := strings.Cut(fields[0], "@")
	reply := func(message string) {
		if err := b.send(ctx, msg.From.ID, message); err != nil {
			log.Printf("ответ Telegram: %v", err)
		}
	}

	switch cmd {
	case "/start", "/id":
		message := "Ваш Telegram ID: " + id + "\n"
		if _, ok := b.store.person(id); ok {
			message += "Аккаунт активен. Команда /login выдаёт одноразовый код для сайта."
		} else {
			message += "Отправьте этот ID или свой @ник администратору, чтобы он зарегистрировал вас."
		}
		if b.admins[msg.From.ID] {
			message += "\nРегистрация участника: /register Telegram_ID или /register @ник."
			message += "\nУдаление участника: /remove Telegram_ID или /remove @ник."
		}
		reply(message)
	case "/login":
		person, ok := b.store.person(id)
		if !ok {
			reply("Попросите администратора зарегистрировать вас. Ваш Telegram ID: " + id)
			return
		}
		code := b.auth.issue(b.auth.codes, person.key(), 5*time.Minute)
		reply("Код входа в календарь:\n" + code + "\n\nВведите его на сайте в разделе «Через Telegram». Код действует 5 минут и используется один раз.")
	case "/register":
		if !b.admins[msg.From.ID] {
			reply("Эта команда доступна администраторам.")
			return
		}
		if len(fields) != 2 {
			reply("Используйте /register Telegram_ID или /register @ник.")
			return
		}
		c, ok := b.store.findContact(fields[1])
		if !ok {
			reply("Участник не найден. Попросите его написать боту /start и сообщить вам свой ID или @ник.")
			return
		}
		password := randomToken()
		person, err := b.store.register(c, passwordHash(password))
		if err != nil {
			if errors.Is(err, errExists) || errors.Is(err, errLogin) {
				reply(err.Error())
			} else {
				log.Printf("регистрация: %v", err)
				reply("Не удалось сохранить аккаунт.")
			}
			return
		}
		credentials := fmt.Sprintf("Новый участник календаря: %s\nTelegram ID: %d\nЛогин: %s\nПароль: %s", person.Name, c.ID, person.Login, password)
		delivered := 0
		for owner := range b.owners {
			if err := b.send(ctx, owner, credentials); err != nil {
				log.Printf("доставка реквизитов владельцу %d: %v", owner, err)
				continue
			}
			delivered++
		}
		switch {
		case delivered == 0:
			if err := b.store.removeRegistration(person.ID); err != nil {
				log.Printf("откат регистрации: %v", err)
				reply("Аккаунт создан. Не удалось передать пароль владельцам. Участник может войти по команде /login.")
				return
			}
			reply("Владельцы не получили данные. Попросите их написать боту /start и повторите регистрацию.")
		case delivered < len(b.owners):
			reply(fmt.Sprintf("Участник зарегистрирован. Логин и пароль получили %d из %d владельцев.", delivered, len(b.owners)))
		case !b.owners[msg.From.ID]:
			reply("Участник зарегистрирован. Логин и пароль отправлены владельцам.")
		}
	case "/remove":
		if !b.admins[msg.From.ID] {
			reply("Эта команда доступна администраторам.")
			return
		}
		if len(fields) != 2 {
			reply("Используйте /remove Telegram_ID или /remove @ник.")
			return
		}
		target := fields[1]
		if strings.HasPrefix(target, "@") {
			c, ok := b.store.findContact(target)
			if !ok {
				reply("Не удалось определить участника по нику. Укажите его Telegram ID.")
				return
			}
			target = strconv.FormatInt(c.ID, 10)
		}
		person, err := b.store.removeAccount(target)
		switch {
		case errors.Is(err, errPerson):
			reply("Участник не зарегистрирован. Проверьте Telegram ID.")
		case err != nil:
			log.Printf("удаление участника: %v", err)
			reply("Не удалось удалить аккаунт.")
		default:
			reply(fmt.Sprintf("Участник %s (ID %s) удалён. Его смены освобождены.", person.Name, person.ID))
		}
	}
}

func (b *telegram) deliver(ctx context.Context, wake <-chan struct{}) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		for _, n := range b.store.dueNotifications(time.Now()) {
			if ctx.Err() != nil {
				return
			}
			if !b.store.notificationPending(n.ID) {
				continue
			}
			id, err := strconv.ParseInt(n.UserID, 10, 64)
			if err != nil {
				log.Printf("некорректный Telegram ID для уведомления %s", n.ID)
				continue
			}
			err = b.send(ctx, id, n.Text)
			var delay time.Duration
			if err != nil {
				log.Printf("уведомление %s: %v", n.ID, err)
				var apiError *telegramError
				if errors.As(err, &apiError) {
					delay = time.Duration(apiError.RetryAfter) * time.Second
				}
			}
			if err := b.store.finishNotification(n.ID, err == nil, delay); err != nil {
				log.Printf("сохранение очереди уведомлений: %v", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-wake:
		}
	}
}
