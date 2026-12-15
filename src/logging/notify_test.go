package logging

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"explo/src/config"
)

// logTo returns a logger set up like Init's, writing to the returned buffer.
func logTo(t *testing.T, cfg *config.Config) (*slog.Logger, *bytes.Buffer) {
	t.Helper()
	configureRedaction(cfg)
	out := &bytes.Buffer{}
	if !notifEnabled(cfg.NotifyCfg) {
		t.Fatal("a webhook URL alone must turn notifications on")
	}
	logger := slog.New(newRedactingHandler(&notifyHandler{handler: slog.NewTextHandler(out, nil), notify: InitNotify(cfg.NotifyCfg)}))
	old := slog.Default()
	slog.SetDefault(logger)
	t.Cleanup(func() { slog.SetDefault(old); configureRedaction(&config.Config{}) })
	return logger, out
}

func TestDiscordWebhook(t *testing.T) {
	status := http.StatusNoContent // what Discord answers
	var got struct {
		Content         string              `json:"content"`
		AllowedMentions map[string][]string `json:"allowed_mentions"`
	}
	posts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		posts++
		body, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") || json.Unmarshal(body, &got) != nil {
			t.Errorf("%s %s %s", r.Method, r.Header.Get("Content-Type"), body)
		}
		w.WriteHeader(status)
	}))
	defer srv.Close()
	cfg := &config.Config{}
	cfg.NotifyCfg.Discord.WebhookURL = srv.URL + "/api/webhooks/1/s3cret"
	logger, out := logTo(t, cfg)

	logger.Info("an ordinary line")
	if posts != 0 {
		t.Fatal("only lines marked notify are sent")
	}
	logger.Info("Upgraded: @everyone (Jailer)", "notify", true)
	if posts != 1 || !strings.Contains(got.Content, "Upgraded: @everyone (Jailer)") {
		t.Fatalf("%d posts, content %q", posts, got.Content)
	}
	if parse, ok := got.AllowedMentions["parse"]; !ok || len(parse) != 0 {
		t.Errorf("a song title must not ping anyone: allowed_mentions %v", got.AllowedMentions)
	}
	logger.Info(strings.Repeat("அ", 3000), "notify", true)
	if n := utf8.RuneCountInString(got.Content); n > 2000 || !utf8.ValidString(got.Content) {
		t.Errorf("Discord refuses more than 2000 characters, sent %d", n)
	}

	out.Reset()
	status = http.StatusNotFound // the webhook was deleted
	logger.Info("Upgraded: Hukum (Jailer)", "notify", true)
	if !strings.Contains(out.String(), "notification failed") || !strings.Contains(out.String(), "404") {
		t.Errorf("a refused message must be logged: %s", out)
	}
	srv.Close() // Discord can't be reached: Go's error quotes the URL
	logger.Info("Upgraded: Hukum (Jailer)", "notify", true)
	if strings.Contains(out.String(), "s3cret") {
		t.Errorf("the webhook URL is a secret: %s", out)
	}
}
