package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
)

var envKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func loadSettings(path string) (func(string) string, error) {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return os.Getenv, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()

	settings := make(map[string]string)
	scanner := bufio.NewScanner(file)
	for lineNo := 1; scanner.Scan(); lineNo++ {
		line := scanner.Text()
		if lineNo == 1 {
			line = strings.TrimPrefix(line, "\uFEFF")
		}
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if strings.HasPrefix(key, "export ") || strings.HasPrefix(key, "export\t") {
			key = strings.TrimPrefix(key, "export")
		}
		key = strings.TrimSpace(key)
		if !ok || !envKeyPattern.MatchString(key) {
			return nil, fmt.Errorf("%s, строка %d: ожидается ИМЯ=значение", path, lineNo)
		}
		value, ok = envValue(value)
		if !ok {
			return nil, fmt.Errorf("%s, строка %d: неверно оформлено значение в кавычках", path, lineNo)
		}
		settings[key] = value
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("чтение %s: %w", path, err)
	}
	return func(key string) string {
		if value, ok := os.LookupEnv(key); ok {
			return value
		}
		return settings[key]
	}, nil
}

func envValue(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", true
	}
	switch value[0] {
	case '\'':
		literal, rest, ok := strings.Cut(value[1:], "'")
		return literal, ok && onlyEnvComment(rest)
	case '"':
		quoted, err := strconv.QuotedPrefix(value)
		if err != nil || !onlyEnvComment(value[len(quoted):]) {
			return "", false
		}
		literal, err := strconv.Unquote(quoted)
		return literal, err == nil
	default:
		for i := 0; i < len(value); i++ {
			if value[i] == '#' && (i == 0 || value[i-1] == ' ' || value[i-1] == '\t') {
				return strings.TrimSpace(value[:i]), true
			}
		}
		return value, true
	}
}

func onlyEnvComment(value string) bool {
	value = strings.TrimSpace(value)
	return value == "" || strings.HasPrefix(value, "#")
}
