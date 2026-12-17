package mailer_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/frankandreas/family-hub/backend/internal/config"
	"github.com/frankandreas/family-hub/backend/internal/mailer"
)

// The mail itself: what the hub sends to Resend (every other test replaces this request), and the browser tests' outbox
// file. Invented addresses.

var mail = mailer.Mail{
	From: "hub@example.org", To: []string{"lena@example.org"}, Subject: "Subject", Text: "Text", HTML: "<p>Text</p>",
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func answer(status int) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(`{"message": "lena@example.org"}`))}
}

func TestTheRequestToResend(t *testing.T) {
	m := mailer.New(config.Settings{ResendAPIKey: "re_test_key"})
	var sent *http.Request
	var body []byte
	m.SetTransport(transport(func(r *http.Request) (*http.Response, error) {
		sent = r
		body, _ = io.ReadAll(r.Body)
		return answer(200), nil
	}))
	if err := m.Send(mail); err != nil {
		t.Fatal(err)
	}
	if sent.URL.String() != "https://api.resend.com/emails" || sent.Method != "POST" {
		t.Errorf("%s %s", sent.Method, sent.URL)
	}
	for name, want := range map[string]string{
		"Authorization": "Bearer re_test_key", "Content-Type": "application/json", "User-Agent": "family-hub",
	} {
		if got := sent.Header.Get(name); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	var got any
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"from": "hub@example.org", "to": []any{"lena@example.org"}, "subject": "Subject", "text": "Text",
		"html": "<p>Text</p>",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s", body)
	}
	// A Resend that hangs never holds the mailer for ever
	if m.Timeout() != 20*time.Second {
		t.Errorf("waits %s", m.Timeout())
	}
}

func TestTheBrowserTestsOutbox(t *testing.T) {
	path := filepath.Join(t.TempDir(), "outbox.jsonl")
	m := mailer.New(config.Settings{ResendAPIKey: "re_test_key", MailOutbox: path})
	m.SetTransport(transport(func(*http.Request) (*http.Response, error) {
		t.Error("no mail leaves the machine")
		return nil, errors.New("no")
	}))
	other := mailer.Mail{From: mail.From, To: []string{"max@example.org"}, Subject: "Other", Text: "More\n\nlines"}
	for _, mail := range []mailer.Mail{mail, other} {
		if err := m.Send(mail); err != nil {
			t.Fatal(err)
		}
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"to":["lena@example.org"],"subject":"Subject","text":"Text"}
{"to":["max@example.org"],"subject":"Other","text":"More\n\nlines"}
`
	if string(content) != want {
		t.Errorf("%s, want %s", content, want)
	}
}

// The text as it is, and as HTML with the link clickable and everything else escaped.
func TestALinkIsClickable(t *testing.T) {
	m := mailer.New(config.Settings{MailFrom: "hub@example.org"})
	sent := make(chan mailer.Mail, 1)
	m.Send = func(mail mailer.Mail) error { sent <- mail; return nil }
	link := "https://home.local.example.ch/reset-pin#token=abc"
	text := "Hello <b>Lena</b>\n\nUse:\n" + link + "\n\n\"Bye\" & more"
	m.SendLink("lena@example.org", "Subject", text, link, "Test")
	want := mailer.Mail{
		From: "hub@example.org", To: []string{"lena@example.org"}, Subject: "Subject", Text: text,
		HTML: `<p>Hello &lt;b&gt;Lena&lt;/b&gt;</p><p>Use:<br><a href="` + link + `">` + link +
			`</a></p><p>&#34;Bye&#34; &amp; more</p>`,
	}
	if got := <-sent; !reflect.DeepEqual(got, want) {
		t.Errorf("%+v\nwant %+v", got, want)
	}
}

// One at a time, in the order they were handed over; one that fails doesn't stop the next.
func TestMailsGoOutOneAfterTheOther(t *testing.T) {
	var logged bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })
	m := mailer.New(config.Settings{})
	if !m.Wait(t.Context()) {
		t.Error("nothing was handed over, but it waits")
	}
	var mu sync.Mutex
	var sent []string
	running := 0
	release := make(chan struct{})
	m.Send = func(mail mailer.Mail) error {
		mu.Lock()
		running++
		if running > 1 {
			t.Error("two at once")
		}
		mu.Unlock()
		<-release
		mu.Lock()
		defer mu.Unlock()
		running--
		sent = append(sent, mail.Subject)
		if mail.Subject == "2" {
			return errors.New("can't reach lena@example.org")
		}
		return nil
	}
	for _, subject := range []string{"1", "2", "3"} {
		m.SendLink("lena@example.org", subject, "text", "link", "Test")
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if m.Wait(ended) {
		t.Error("three are waiting, but none is waited for")
	}
	close(release)
	if !m.Wait(t.Context()) {
		t.Error("the wait was cut off")
	}
	if !reflect.DeepEqual(sent, []string{"1", "2", "3"}) {
		t.Errorf("sent %q", sent)
	}
	if text := logged.String(); !strings.Contains(text, `msg="Test mail failed" error=*errors.errorString`) ||
		strings.Contains(text, "@") {
		t.Errorf("logged %q", text)
	}
	// And again after a pause, also with an ended context when nothing waits
	m.SendLink("lena@example.org", "4", "text", "link", "Test")
	if !m.Wait(t.Context()) || len(sent) != 4 || !m.Wait(ended) {
		t.Errorf("sent %q", sent)
	}
}

func TestARefusedMailFails(t *testing.T) {
	m := mailer.New(config.Settings{})
	for _, status := range []int{302, 401, 422, 500} {
		m.SetTransport(transport(func(*http.Request) (*http.Response, error) { return answer(status), nil }))
		if err := m.Send(mail); err == nil || strings.Contains(err.Error(), "lena") {
			t.Errorf("%d: %v, want an error without the address", status, err)
		}
	}
}
