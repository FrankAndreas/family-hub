package mailer

import (
	"net/http"
	"time"
)

// SetTransport replaces the way to Resend, and Timeout is how long one mail may take.
func (m *Mailer) SetTransport(transport http.RoundTripper) { m.client.Transport = transport }

func (m *Mailer) Timeout() time.Duration { return m.client.Timeout }
