package config

import (
	"strings"
	"testing"
)

func TestLoad_BadChatIDErrorNamesThePositionNotTheValue(t *testing.T) {
	_, err := Load(env(map[string]string{"TELEGRAM_BOT_TOKEN": "tok", "A2A_URL": "http://agent", "TELEGRAM_ALLOWED_CHAT_IDS": "1, SENTINEL-VALUE ,3"}))
	if err == nil || !strings.Contains(err.Error(), "TELEGRAM_ALLOWED_CHAT_IDS") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "SENTINEL-VALUE") {
		t.Fatalf("the invalid value is echoed: %v", err)
	}
	if !strings.Contains(err.Error(), "position 2") {
		t.Fatalf("the error must say which position is invalid: %v", err)
	}
}
