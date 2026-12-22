package dropbox

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

const testKey = "abc123def456ghi"

// pkceDropbox prüft wie Dropbox: Code + Verifier müssen zur Challenge aus dem
// Freigabe-Link passen, und es darf kein App-Secret mitkommen.
func pkceDropbox(t *testing.T, challenge, scope string, refreshOK, accountOK bool) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fail := func(e string) { w.WriteHeader(400); w.Write([]byte(`{"error":"` + e + `"}`)) }
		if r.URL.Path == "/2/users/get_current_account" {
			if !accountOK {
				fail("boom")
				return
			}
			w.Write([]byte(`{"name":{"display_name":"Test Konto"}}`))
			return
		}
		r.ParseForm()
		if _, _, basic := r.BasicAuth(); basic || r.PostForm.Get("client_id") != testKey {
			fail("invalid_client")
			return
		}
		if r.PostForm.Get("grant_type") == "refresh_token" {
			if !refreshOK || r.PostForm.Get("refresh_token") != "RT" {
				fail("invalid_grant")
				return
			}
			w.Write([]byte(`{"access_token":"AT2","expires_in":14400}`))
			return
		}
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if r.PostForm.Get("code") != "GOOD" || base64.RawURLEncoding.EncodeToString(sum[:]) != challenge {
			fail("invalid_grant")
			return
		}
		w.Write([]byte(`{"access_token":"AT","expires_in":14400,"refresh_token":"RT","scope":"` + scope + `"}`))
	}))
	t.Cleanup(srv.Close)
	c := New(Config{AppKey: testKey, RefreshToken: "RT", PKCE: true})
	c.SetEndpoints(srv.URL+"/oauth2/token", srv.URL, srv.URL)
	return c
}

func start(t *testing.T) (AuthStart, string) {
	t.Helper()
	st, err := StartAuth(testKey)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(st.URL)
	q := u.Query()
	if q.Get("client_id") != testKey || q.Get("token_access_type") != "offline" || q.Get("code_challenge_method") != "S256" || len(st.Verifier) < 43 {
		t.Fatalf("start = %+v", st)
	}
	return st, q.Get("code_challenge")
}

func TestLinkWithoutSecret(t *testing.T) {
	st, ch := start(t)
	for _, accountOK := range []bool{true, false} { // Name ist nur Anzeige
		c := pkceDropbox(t, ch, allScopes, true, accountOK)
		l, err := c.Exchange(context.Background(), testKey, st.Verifier, "GOOD")
		if err != nil || l.RefreshToken != "RT" {
			t.Fatalf("accountOK=%v: %+v %v", accountOK, l, err)
		}
	}
	// gespeicherter PKCE-Zugang holt Access-Token ohne Secret
	c := pkceDropbox(t, ch, allScopes, true, true)
	if tok, err := c.token(context.Background()); err != nil || tok != "AT2" {
		t.Errorf("token() = %q %v", tok, err)
	}
}

func TestLinkErrorsCarryStep(t *testing.T) {
	st, ch := start(t)
	other, _ := start(t)
	cases := []struct {
		name, key, verifier, code, scope string
		refreshOK                        bool
		step, want                       string
	}{
		{"alter Code", testKey, st.Verifier, "OLD", allScopes, true, "code", "gilt nicht"},
		{"fremder Verifier", testKey, other.Verifier, "GOOD", allScopes, true, "code", "gilt nicht"},
		{"falsche App", "falsch123", st.Verifier, "GOOD", allScopes, true, "app", "App-Key prüfen"},
		{"Rechte fehlen", testKey, st.Verifier, "GOOD", "files.content.write", true, "app", "sharing.write"},
		{"Probeabruf", testKey, st.Verifier, "GOOD", allScopes, false, "code", "Probeabruf"},
		{"leer", testKey, st.Verifier, "", allScopes, true, "code", "Code fehlt"},
	}
	for _, tc := range cases {
		c := pkceDropbox(t, ch, tc.scope, tc.refreshOK, true)
		_, err := c.Exchange(context.Background(), tc.key, tc.verifier, tc.code)
		var le *LinkError
		if !errors.As(err, &le) || le.Step != tc.step || !strings.Contains(le.Msg, tc.want) {
			t.Errorf("%s: err = %v", tc.name, err)
		}
	}
	c := New(Config{})
	c.SetEndpoints("http://127.0.0.1:1/oauth2/token", "http://127.0.0.1:1", "http://127.0.0.1:1")
	var le *LinkError
	if _, err := c.Exchange(context.Background(), testKey, "v", "GOOD"); !errors.As(err, &le) || le.Step != "network" {
		t.Errorf("unerreichbar: %v", err)
	}
}

func TestStartAuthRejectsNonKeys(t *testing.T) {
	for _, k := range []string{"", "abc", "mein-server-pack", "https://www.dropbox.com/x", "abc123 def456"} {
		if _, err := StartAuth(k); err == nil {
			t.Errorf("%q angenommen", k)
		}
	}
}
