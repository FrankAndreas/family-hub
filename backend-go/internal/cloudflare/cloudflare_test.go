package cloudflare_test

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/frankandreas/family-hub/backend/internal/apitest"
	"github.com/frankandreas/family-hub/backend/internal/cloudflare"
)

var mama = apitest.Person{Name: "Mama", Parent: true, Email: "mama@example.ch"}

// outside is a hub with Cloudflare Access switched on, where Mama is at home.
func outside(t *testing.T) *apitest.World {
	t.Helper()
	w := apitest.New(t, apitest.Access)
	w.AddPerson(mama)
	return w
}

func TestTokenNamesThePerson(t *testing.T) {
	w := apitest.New(t, apitest.Access)
	w.AddPerson(apitest.Person{Name: "Mama", Parent: true, Email: "Mama@Example.ch"})
	me := w.Get("/api/me", apitest.Outside(w.CloudflareToken(" MAMA@example.ch")))
	if me.Want(200, ""); me.JSON()["name"] != "Mama" {
		t.Errorf("%s", me.Body)
	}
	// The second app's audience counts too; the certs were fetched once
	w.Get("/api/me", apitest.Outside(w.CloudflareToken("mama@example.ch", jwt.MapClaims{"aud": apitest.CFAppsAud}))).Want(200, "")
	if want := []string{"https://" + apitest.CFTeam + "/cdn-cgi/access/certs"}; !reflect.DeepEqual(w.Fetched(), want) {
		t.Errorf("fetched %q, want %q", w.Fetched(), want)
	}
}

func TestRefused(t *testing.T) {
	w := outside(t)
	w.AddPerson(apitest.Person{Name: "Tim", Email: "tim@example.ch", Inactive: true})
	w.AddPerson(apitest.Person{Name: "Lena"})
	with := func(name string, value any) string {
		return w.CloudflareToken("mama@example.ch", jwt.MapClaims{name: value})
	}
	for name, token := range map[string]string{
		"nobody":          w.CloudflareToken("nobody@example.ch"),
		"inactive":        w.CloudflareToken("tim@example.ch"),
		"another app":     with("aud", []string{"someone-else"}),
		"expired":         with("exp", w.Now().Add(-5*time.Minute).Unix()),
		"another team":    with("iss", "https://evil.cloudflareaccess.com"),
		"another key":     apitest.Sign(t, jwt.SigningMethodRS256, apitest.NewRSAKey(), apitest.CFKeyID, w.CloudflareClaims("mama@example.ch")),
		"another RSA alg": apitest.Sign(t, jwt.SigningMethodRS512, apitest.CloudflareKey(), apitest.CFKeyID, w.CloudflareClaims("mama@example.ch")),
		// Cloudflare always sets them; a token without one would never expire or fit any application
		"no exp":   with("exp", nil),
		"no aud":   with("aud", nil),
		"no iss":   with("iss", nil),
		"nonsense": "nonsense",
		// Lena has no address: no address is nobody's
		"no email":        with("email", nil),
		"an empty email":  with("email", " "),
		"email as a list": with("email", []string{"mama@example.ch"}),
		"not valid yet":   with("nbf", w.Now().Add(time.Hour).Unix()),
	} {
		if got := w.Get("/api/me", apitest.Outside(token)); got.Status != 401 || got.Detail() != "not_logged_in" {
			t.Errorf("%s: %d %s", name, got.Status, got.Body)
		}
	}
	w.Get("/api/me", apitest.Tunnel).Want(401, "not_logged_in")
	if logged := w.Logs(); strings.Contains(logged, "@example.ch") || strings.Contains(logged, "eyJ") {
		t.Errorf("an address or a token is in the log: %s", logged)
	}
}

// The public key is no secret: whoever signs with it as a password must not get in.
func TestAWrongAlgorithmFromOutside(t *testing.T) {
	w := outside(t)
	der, err := x509.MarshalPKIXPublicKey(&apitest.CloudflareKey().PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	claims := w.CloudflareClaims("mama@example.ch")
	for name, token := range map[string]string{
		"HS256, PEM key": apitest.Sign(t, jwt.SigningMethodHS256,
			pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), apitest.CFKeyID, claims),
		"HS256, DER key": apitest.Sign(t, jwt.SigningMethodHS256, der, apitest.CFKeyID, claims),
		"none":           apitest.Sign(t, jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType, apitest.CFKeyID, claims),
		"the hub's key":  apitest.Sign(t, jwt.SigningMethodEdDSA, w.Key.Private, w.Key.ID, claims),
	} {
		if got := w.Get("/api/me", apitest.Outside(token)); got.Status != 401 {
			t.Errorf("%s: %d %s", name, got.Status, got.Body)
		}
	}
}

func TestNotConfigured(t *testing.T) {
	for _, env := range []map[string]string{
		{"CF_AUDIENCE": apitest.CFAudience}, {"CF_TEAM_DOMAIN": apitest.CFTeam}, nil,
	} {
		w := apitest.New(t, env)
		w.AddPerson(mama)
		w.Get("/api/me", apitest.Outside(w.CloudflareToken("mama@example.ch"))).Want(401, "not_logged_in")
		if got := w.Fetched(); len(got) != 0 {
			t.Errorf("%v: fetched %q", env, got)
		}
	}
}

func TestCertsFetchedAgainAfterAnHour(t *testing.T) {
	w := outside(t)
	start := time.Now()
	for _, step := range []struct {
		after   time.Duration
		fetches int
	}{{0, 1}, {time.Hour, 1}, {time.Hour + time.Second, 2}} {
		w.SetNow(start.Add(step.after))
		w.Get("/api/me", apitest.Outside(w.CloudflareToken("mama@example.ch"))).Want(200, "")
		if got := len(w.Fetched()); got != step.fetches {
			t.Errorf("after %s: fetched %d times, want %d", step.after, got, step.fetches)
		}
	}
}

// Security review 2026-10-29
func TestBrokenCloudflareKeysFailClosedWithoutErrors(t *testing.T) {
	for name, answer := range map[string]string{
		"no kid": `{"keys": [{"kty": "RSA"}]}`, "not JSON": "<html>", "a list": "[]", "null": "null", "empty": "",
		"keys as text": `{"keys": "none"}`, "keys of other kinds": `{"keys": [1, null, {"kid": 1}, {"kid": "test-kid"}]}`,
		"a key of nothing": `{"keys": [{"kid": "test-kid", "kty": "RSA", "n": "", "e": ""}]}`,
		"no base64":        `{"keys": [{"kid": "test-kid", "kty": "RSA", "n": "?", "e": "AQAB"}]}`,
		"a huge exponent":  `{"keys": [{"kid": "test-kid", "kty": "RSA", "n": "AQAB", "e": "AQABAQABAQABAQAB"}]}`,
		"an error":         "",
	} {
		w := outside(t)
		w.Auth.Cloudflare.Fetch = func(context.Context, string) ([]byte, error) {
			if name == "an error" {
				return nil, errors.New("no route to host")
			}
			return []byte(answer), nil
		}
		if got := w.Get("/api/me", apitest.Outside(w.CloudflareToken("mama@example.ch"))); got.Status != 401 {
			t.Errorf("%s: %d %s", name, got.Status, got.Body)
		}
	}
}

// One key the hub can't read doesn't take the others with it.
func TestAnUnknownKindOfKeyBesideAGoodOne(t *testing.T) {
	w := outside(t)
	w.Auth.Cloudflare.Fetch = func(context.Context, string) ([]byte, error) {
		good := string(apitest.CloudflareKeys(apitest.CFKeyID))
		return []byte(strings.Replace(good, "[", `[{"kid": "new", "kty": "AKP", "n": 5}, `, 1)), nil
	}
	w.Get("/api/me", apitest.Outside(w.CloudflareToken("mama@example.ch"))).Want(200, "")
}

// Security review 2026-10-29
func TestUnknownKeyIDFetchesTheKeysAgainOnce(t *testing.T) {
	w := outside(t)
	fetch := w.Auth.Cloudflare.Fetch
	start := time.Now()
	ask := func(after time.Duration, kid string, status, fetches int) {
		t.Helper()
		w.SetNow(start.Add(after))
		token := apitest.Sign(t, jwt.SigningMethodRS256, apitest.CloudflareKey(), kid, w.CloudflareClaims("mama@example.ch"))
		w.Get("/api/me", apitest.Outside(token)).Want(status, "")
		if got := len(w.Fetched()); got != fetches {
			t.Errorf("after %s: fetched %d times, want %d", after, got, fetches)
		}
	}
	// Keys fetched some minutes ago, before Cloudflare rotated: the new kid isn't among them
	w.Auth.Cloudflare.Fetch = func(ctx context.Context, url string) ([]byte, error) {
		_, err := fetch(ctx, url)
		return apitest.CloudflareKeys("old-kid"), err
	}
	ask(0, "old-kid", 200, 1)
	w.Auth.Cloudflare.Fetch = fetch
	ask(5*time.Minute, apitest.CFKeyID, 200, 2)
	// A made-up kid right after doesn't make the hub ask Cloudflare again (one try per minute at most)
	ask(5*time.Minute, "nope", 401, 2)
	ask(6*time.Minute, "nope", 401, 2)
	ask(6*time.Minute+time.Second, "nope", 401, 3)
	// Nor does a token without a kid
	ask(8*time.Minute, "", 401, 4)
	ask(8*time.Minute, "", 401, 4)
}

func TestCloudflareKeysAreFetchedOnceAMinuteAtMost(t *testing.T) {
	w := outside(t)
	fetch := w.Auth.Cloudflare.Fetch
	asked, release := make(chan struct{}, 20), make(chan struct{})
	answer := sync.OnceFunc(func() { close(release) })
	defer answer()
	w.Auth.Cloudflare.Fetch = func(ctx context.Context, url string) ([]byte, error) {
		asked <- struct{}{}
		<-release
		return fetch(ctx, url)
	}
	w.Login(apitest.Admin)
	headers := apitest.Outside(w.CloudflareToken("mama@example.ch"))
	var statuses [20]int
	var all sync.WaitGroup
	for i := range statuses {
		all.Go(func() { statuses[i] = w.Device().Get("/api/me", headers).Status })
	}
	<-asked
	// Cloudflare hasn't answered yet: whoever is at home doesn't wait for it
	home := make(chan int, 1)
	go func() { home <- w.Get("/api/me").Status }()
	select {
	case status := <-home:
		if status != 200 {
			t.Errorf("at home: %d", status)
		}
	case <-time.After(5 * time.Second):
		t.Error("at home: no answer while Cloudflare is asked")
	}
	answer()
	all.Wait()
	for i, status := range statuses {
		if status != 200 {
			t.Errorf("request %d: %d", i, status)
		}
	}
	if got := len(w.Fetched()); got != 1 {
		t.Errorf("fetched %d times, want once", got)
	}
}

// A made-up kid makes the hub ask Cloudflare again; those with a key it has don't wait for that.
func TestAKnownKeyDoesntWaitForAnother(t *testing.T) {
	now := time.Now()
	c := cloudflare.New(apitest.CFTeam, []string{apitest.CFAudience}, func() time.Time { return now })
	asked, release := make(chan struct{}, 1), make(chan struct{})
	c.Fetch = func(context.Context, string) ([]byte, error) { return apitest.CloudflareKeys(apitest.CFKeyID), nil }
	claims := jwt.MapClaims{"email": "mama@example.ch", "aud": apitest.CFAudience, "iss": "https://" + apitest.CFTeam,
		"exp": now.Add(time.Hour).Unix()}
	good := apitest.Sign(t, jwt.SigningMethodRS256, apitest.CloudflareKey(), apitest.CFKeyID, claims)
	if email, ok := c.Email(t.Context(), good, ""); !ok || email != "mama@example.ch" {
		t.Fatalf("%q %v", email, ok)
	}
	now = now.Add(5 * time.Minute)
	c.Fetch = func(context.Context, string) ([]byte, error) {
		asked <- struct{}{}
		<-release
		return apitest.CloudflareKeys(apitest.CFKeyID), nil
	}
	madeUp := make(chan bool)
	go func() {
		_, ok := c.Email(context.Background(), apitest.Sign(t, jwt.SigningMethodRS256, apitest.CloudflareKey(), "nope", claims), "")
		madeUp <- ok
	}()
	<-asked
	found := make(chan bool, 1)
	go func() { _, ok := c.Email(context.Background(), good, ""); found <- ok }()
	select {
	case ok := <-found:
		if !ok {
			t.Error("the good token is refused")
		}
	case <-time.After(5 * time.Second):
		t.Error("the good token waits")
	}
	close(release)
	if <-madeUp {
		t.Error("the made-up key counts")
	}
}

// The keys are for everybody: a request that goes away while they are fetched must not leave the hub without them for a
// minute.
func TestARequestThatGoesAwayDoesntStopTheFetch(t *testing.T) {
	w := outside(t)
	token := w.CloudflareToken("mama@example.ch")
	ctx, leave := context.WithCancel(t.Context())
	fetch := w.Auth.Cloudflare.Fetch
	w.Auth.Cloudflare.Fetch = func(ctx context.Context, url string) ([]byte, error) {
		leave()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return fetch(ctx, url)
	}
	w.Auth.Cloudflare.Email(ctx, token, "")
	w.Get("/api/me", apitest.Outside(token)).Want(200, "")
	if got := len(w.Fetched()); got != 1 {
		t.Errorf("fetched %d times, want once", got)
	}
}

// hub#12: an app with an application of its own takes no other's token.
func TestOnlyTheAudienceAskedFor(t *testing.T) {
	w := outside(t)
	for _, c := range []struct {
		made, asked string
		want        bool
	}{
		{apitest.CFAudience, apitest.CFAudience, true},
		{apitest.CFAudience, "aud-of-chat", false},
		{"aud-of-chat", "aud-of-chat", true},
		{"aud-of-chat", "", false},
	} {
		token := w.CloudflareToken("mama@example.ch", jwt.MapClaims{"aud": []string{c.made}})
		if _, ok := w.Auth.Cloudflare.Email(t.Context(), token, c.asked); ok != c.want {
			t.Errorf("made for %q, asked for %q: %v", c.made, c.asked, ok)
		}
	}
}

// Security review 2026-11-07: without Cf-Connecting-Ip the request didn't come through Cloudflare, so its token may have
// leaked (an app's log); at home only the hub's own login counts. The apps' routes: with the tiles.
func TestACloudflareTokenCountsForNothingAtHome(t *testing.T) {
	w := outside(t)
	atHome := apitest.Outside(w.CloudflareToken("mama@example.ch"))
	delete(atHome, "Cf-Connecting-Ip")
	w.Get("/api/me", atHome).Want(401, "not_logged_in")
}

func TestFetchingTheKeys(t *testing.T) {
	status, body := http.StatusOK, `{"keys": []}`
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		rw.WriteHeader(status)
		_, _ = rw.Write([]byte(body))
	}))
	defer server.Close()
	c := cloudflare.New(apitest.CFTeam, nil, time.Now)
	if got, err := c.Fetch(t.Context(), server.URL); err != nil || string(got) != body {
		t.Errorf("%q %v", got, err)
	}
	status = http.StatusBadGateway
	if got, err := c.Fetch(t.Context(), server.URL); err == nil {
		t.Errorf("502: %q, want an error", got)
	}
}

// Why the keys can't be read, without the address asked or any other: as the Python backend logs it.
func TestAFailedFetchLogsOnlyItsKind(t *testing.T) {
	const address = "https://family.cloudflareaccess.com/cdn-cgi/access/certs"
	refused := &url.Error{Op: "Get", URL: address, Err: &net.OpError{
		Op: "dial", Net: "tcp", Addr: &net.TCPAddr{IP: net.IPv4(203, 0, 113, 9), Port: 443}, Err: errors.New("refused by 203.0.113.9"),
	}}
	unknown := &url.Error{Op: "Get", URL: address, Err: &net.DNSError{Err: "no such host", Name: apitest.CFTeam, Server: "203.0.113.9"}}
	slow := &url.Error{Op: "Get", URL: address, Err: context.DeadlineExceeded}
	for _, c := range []struct {
		answer string
		err    error
		kind   string
	}{
		{"", refused, "*errors.errorString"},
		{"", unknown, "*net.DNSError"},
		{"", slow, "timeout"},
		{"<html>203.0.113.9", nil, "*json.SyntaxError"},
	} {
		w := outside(t)
		w.Auth.Cloudflare.Fetch = func(context.Context, string) ([]byte, error) { return []byte(c.answer), c.err }
		w.Get("/api/me", apitest.Outside(w.CloudflareToken("mama@example.ch"))).Want(401, "not_logged_in")
		logged := w.Logs()
		if !strings.Contains(logged, "Cloudflare Access keys not readable") || !strings.Contains(logged, c.kind) {
			t.Errorf("logged %q, want %s", logged, c.kind)
		}
		for _, private := range []string{"203.0.113.9", apitest.CFTeam, "https:"} {
			if strings.Contains(logged, private) {
				t.Errorf("%s is in the log: %s", private, logged)
			}
		}
	}
}

func TestAnAnswerThatIsNoSuccessLogsItsStatus(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	w := outside(t)
	w.Auth.Cloudflare.Fetch = func(ctx context.Context, _ string) ([]byte, error) {
		return cloudflare.New(apitest.CFTeam, nil, time.Now).Fetch(ctx, server.URL)
	}
	w.Get("/api/me", apitest.Outside(w.CloudflareToken("mama@example.ch"))).Want(401, "not_logged_in")
	if logged := w.Logs(); !strings.Contains(logged, "status 404") || strings.Contains(logged, server.URL) {
		t.Errorf("logged %q, want status 404 alone", logged)
	}
}
