package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadSettings(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	input := "\uFEFF# Настройки\r\n" +
		"export SMENA_TEST_FILE_TOKEN='fake-token#literal'\r\n" +
		"SMENA_TEST_FILE_OWNERS=\"123, 456\" # владельцы\r\n" +
		"SMENA_TEST_FILE_ADMINS=789 # администраторы\r\n" +
		"SMENA_TEST_FILE_USERNAME=from-file\r\n"
	if err := os.WriteFile(path, []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SMENA_TEST_FILE_USERNAME", "from-environment")
	setting, err := loadSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"SMENA_TEST_FILE_TOKEN":    "fake-token#literal",
		"SMENA_TEST_FILE_OWNERS":   "123, 456",
		"SMENA_TEST_FILE_ADMINS":   "789",
		"SMENA_TEST_FILE_USERNAME": "from-environment",
	} {
		if got := setting(key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	missing, err := loadSettings(filepath.Join(dir, "missing.env"))
	if err != nil || missing("SMENA_TEST_FILE_USERNAME") != "from-environment" {
		t.Fatal("missing .env should use the process environment")
	}
	if err := os.WriteFile(path, []byte("TELEGRAM_BOT_TOKEN='fake-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadSettings(path); err == nil || !strings.Contains(err.Error(), "строка 1") || strings.Contains(err.Error(), "fake-secret") {
		t.Fatalf("expected a line number and no secret in the error, got %v", err)
	}
}
