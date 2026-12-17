package main

import (
	"context"
	"embed"
	"errors"
	"flag"
	"io/fs"
	"log"
	"maps"
	"net"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

//go:embed web/*
var assets embed.FS

var botNamePattern = regexp.MustCompile(`^[a-zA-Z0-9_]{5,32}$`)

func telegramIDs(value string) (map[int64]bool, error) {
	ids := make(map[int64]bool)
	if strings.TrimSpace(value) == "" {
		return ids, nil
	}
	for _, field := range strings.Split(value, ",") {
		id, err := strconv.ParseInt(strings.TrimSpace(field), 10, 64)
		if err != nil || id <= 0 {
			return nil, errors.New("ожидаются положительные числовые Telegram ID через запятую")
		}
		ids[id] = true
	}
	return ids, nil
}

func main() {
	demo := flag.Bool("demo", false, "локальная демонстрация с вымышленными сменами")
	addr := flag.String("addr", "127.0.0.1:8080", "адрес HTTP-сервера")
	dataPath := flag.String("data", "data/smena.json", "путь к локальному файлу данных")
	secure := flag.Bool("secure", false, "устанавливать cookie только для HTTPS")
	flag.Parse()

	host, _, err := net.SplitHostPort(*addr)
	if err != nil {
		log.Fatal(err)
	}
	ip := net.ParseIP(host)
	loopback := host == "localhost" || (ip != nil && ip.IsLoopback())
	if *demo && !loopback {
		log.Fatal("деморежим доступен только на localhost")
	}
	if !loopback && !*secure {
		log.Fatal("для внешнего адреса укажите -secure и разместите приложение за HTTPS-прокси")
	}

	path := *dataPath
	if *demo {
		path = ""
	}
	s, err := openStore(path)
	if err != nil {
		log.Fatalf("хранилище: %v", err)
	}
	web, err := fs.Sub(assets, "web")
	if err != nil {
		log.Fatal(err)
	}
	app := &application{
		store: s, auth: newAuth(), demo: *demo, secure: *secure, wake: make(chan struct{}, 1),
		assets: http.FileServer(http.FS(web)),
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *demo {
		seedDemo(s, time.Now())
	} else {
		setting, err := loadSettings(".env")
		if err != nil {
			log.Fatal(err)
		}
		token := strings.TrimSpace(setting("TELEGRAM_BOT_TOKEN"))
		owners, err := telegramIDs(setting("TELEGRAM_OWNER_ID"))
		if err != nil {
			log.Fatalf("TELEGRAM_OWNER_ID: %v", err)
		}
		if token == "" || len(owners) == 0 {
			log.Fatal("укажите TELEGRAM_BOT_TOKEN и TELEGRAM_OWNER_ID или запустите -demo")
		}
		admins, err := telegramIDs(setting("TELEGRAM_ADMIN_IDS"))
		if err != nil {
			log.Fatalf("TELEGRAM_ADMIN_IDS: %v", err)
		}
		maps.Copy(admins, owners)
		bot := &telegram{
			baseURL: "https://api.telegram.org/bot" + token, owners: owners, admins: admins,
			client: &http.Client{Timeout: 35 * time.Second}, store: s, auth: app.auth,
		}
		if name := strings.TrimPrefix(strings.TrimSpace(setting("TELEGRAM_BOT_USERNAME")), "@"); name != "" {
			if !botNamePattern.MatchString(name) {
				log.Fatal("некорректный TELEGRAM_BOT_USERNAME")
			}
			app.botURL = "https://t.me/" + name
		} else {
			var me struct {
				Username string `json:"username"`
			}
			probe, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := bot.call(probe, "getMe", nil, &me)
			cancel()
			if err != nil || !botNamePattern.MatchString(me.Username) {
				log.Printf("не удалось получить имя бота (%v), можно указать TELEGRAM_BOT_USERNAME", err)
			} else {
				app.botURL = "https://t.me/" + me.Username
			}
		}
		app.notify = true
		go bot.poll(ctx)
		go bot.deliver(ctx, app.wake)
	}

	server := &http.Server{
		Addr: *addr, Handler: app.routes(), ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 15 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: 60 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()
	log.Printf("Смена слушает %s", *addr)
	if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

func seedDemo(s *store, now time.Time) {
	people := []Person{
		{ID: "1", Name: "Анна Морозова", Login: "anna_m", Color: "#cf4d86"},
		{ID: "2", Name: "Мария Соколова", Login: "maria_s", Color: "#9568ce"},
		{ID: "3", Name: "Алексей Волков", Login: "alex_v", Color: "#4b9b80"},
		{ID: "4", Name: "Елена Орлова", Login: "elena_o", Color: "#c27b42"},
		{ID: "5", Name: "Дмитрий Левин", Login: "dmitry_l", Color: "#5b86c2"},
		{ID: "6", Name: "София Ким", Login: "sofia_k", Color: "#c2667e"},
	}
	for _, p := range people {
		s.data.Accounts[p.ID] = account{Person: p}
	}
	pairs := []day{
		{"1", "3"}, {"2", "4"}, {"5", "6"}, {"1", "2"}, {"3", "5"}, {"4", "6"}, {"2", "1"},
		{"3", "5"}, {"4", "2"}, {"1", "6"}, {"5", "3"}, {"2", "4"}, {"6", "1"}, {"3", "2"},
		{"4", "5"}, {"6", "3"}, {"1", "2"}, {"3", "5"}, {"4", "6"}, {"2", "1"}, {"5", "4"},
		{"1", "6"}, {"3", "2"}, {"5", "1"}, {"6", "3"}, {"2", "5"}, {"1", "4"}, {"6", "2"},
		{"3", "4"}, {"5", "6"}, {"1", "3"},
	}
	for change := -2; change <= 2; change++ {
		month := time.Date(now.Year(), now.Month()+time.Month(change), 1, 12, 0, 0, 0, now.Location())
		days := month.AddDate(0, 1, -1).Day()
		for i := 0; i < days; i++ {
			assignment := pairs[(i+3*len(pairs)+change*5)%len(pairs)]
			if (i+1)%11 == 0 {
				assignment[1] = ""
			}
			s.data.Days[month.AddDate(0, 0, i).Format(time.DateOnly)] = assignment
		}
	}
}
