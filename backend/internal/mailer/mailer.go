// Package mailer sends the hub's mails through the Resend API: a link for a forgotten PIN or a new e-mail address.
//
// Mails go out after the answer (security review 2026-10-30): how long the answer took would tell who has an address,
// and Resend's round trip shouldn't hold a request. One at a time is plenty for a family. No link, token or address
// reaches a log line.
package mailer

import (
	"bytes"
	"context"
	"encoding/json"
	"html"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/frankandreas/family-hub/backend/internal/config"
	"github.com/frankandreas/family-hub/backend/internal/neterr"
)

const (
	resendURL = "https://api.resend.com/emails"
	// timeout: a Resend that hangs never holds the mails behind it for ever.
	timeout = 20 * time.Second
)

// Mail is what Resend gets.
type Mail struct {
	From    string   `json:"from"`
	To      []string `json:"to"`
	Subject string   `json:"subject"`
	Text    string   `json:"text"`
	HTML    string   `json:"html"`
}

// Mailer sends mails in the background, one after the other.
type Mailer struct {
	// Send sends one mail. Tests replace it, before the first one.
	Send func(Mail) error

	settings config.Settings
	client   http.Client

	mu      sync.Mutex
	waiting []job
	// idle is closed once everything handed over is sent (or has failed); nil while nothing was ever handed over.
	idle    chan struct{}
	sending bool
}

type job struct {
	mail Mail
	kind string
}

// New is the mailer with these settings.
func New(s config.Settings) *Mailer {
	m := &Mailer{settings: s, client: http.Client{Timeout: timeout}}
	m.Send = m.resend
	return m
}

// Configured tells whether mails are set up.
func (m *Mailer) Configured() bool { return m.settings.MailConfigured() }

// SendLink mails `text` (which contains `link`) to one address, in the background: it returns at once. kind names the
// mail in a failure's log line.
func (m *Mailer) SendLink(to, subject, text, link, kind string) {
	mail := Mail{m.settings.MailFrom, []string{to}, subject, text, htmlBody(text, link)}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.waiting = append(m.waiting, job{mail, kind})
	if !m.sending {
		m.sending, m.idle = true, make(chan struct{})
		go m.deliver()
	}
}

// deliver sends what waits, and ends when nothing does.
func (m *Mailer) deliver() {
	for {
		m.mu.Lock()
		if len(m.waiting) == 0 {
			m.sending = false
			close(m.idle)
			m.mu.Unlock()
			return
		}
		next := m.waiting[0]
		m.waiting = m.waiting[1:]
		m.mu.Unlock()
		if err := m.Send(next.mail); err != nil {
			// Whatever went wrong, nobody waits for it
			slog.Warn(next.kind+" mail failed", "error", neterr.Kind(err))
		}
	}
}

// Wait waits until the mails handed over so far are sent or have failed, at most until ctx ends: then it is false.
func (m *Mailer) Wait(ctx context.Context) bool {
	m.mu.Lock()
	idle, sending := m.idle, m.sending
	m.mu.Unlock()
	if !sending {
		return true
	}
	select {
	case <-idle:
		return true
	case <-ctx.Done():
		return false
	}
}

func (m *Mailer) resend(mail Mail) error {
	if m.settings.MailOutbox != "" {
		return keep(m.settings.MailOutbox, mail)
	}
	body, err := json.Marshal(mail)
	if err != nil {
		return err
	}
	request, err := http.NewRequest(http.MethodPost, resendURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+m.settings.ResendAPIKey)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("User-Agent", "family-hub")
	answer, err := m.client.Do(request)
	if err != nil {
		return err
	}
	answer.Body.Close()
	if answer.StatusCode < 200 || answer.StatusCode > 299 {
		return neterr.Status(answer.StatusCode)
	}
	return nil
}

// keep appends the mail to the browser tests' file, a JSON object per line: they read the mails there instead of
// sending them.
func keep(path string, mail Mail) error {
	line, err := json.Marshal(struct {
		To      []string `json:"to"`
		Subject string   `json:"subject"`
		Text    string   `json:"text"`
	}{mail.To, mail.Subject, mail.Text})
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := file.Write(append(line, '\n')); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

// htmlBody is the text as simple HTML with the link clickable, everything escaped.
func htmlBody(text, link string) string {
	link = html.EscapeString(link)
	safe := strings.ReplaceAll(html.EscapeString(text), link, `<a href="`+link+`">`+link+`</a>`)
	return "<p>" + strings.NewReplacer("\n\n", "</p><p>", "\n", "<br>").Replace(safe) + "</p>"
}
