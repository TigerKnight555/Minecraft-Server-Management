package dropbox

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// exchangeClient: Fake, der nur den Code "GOOD" mit App k/s annimmt.
func exchangeClient(t *testing.T, scope string, gotForm *url.Values) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/oauth2/token"):
			r.ParseForm()
			if gotForm != nil {
				*gotForm = r.PostForm
			}
			if u, p, _ := r.BasicAuth(); u != "k" || p != "s" {
				w.WriteHeader(400)
				w.Write([]byte(`{"error": "invalid_client: Invalid client_id or client_secret"}`))
				return
			}
			if r.PostForm.Get("code") != "GOOD" {
				w.WriteHeader(400)
				w.Write([]byte(`{"error": "invalid_grant", "error_description": "code has expired"}`))
				return
			}
			w.Write([]byte(`{"access_token":"AT","expires_in":14400,"refresh_token":"RT","scope":"` + scope + `"}`))
		case r.URL.Path == "/2/users/get_current_account":
			w.Write([]byte(`{"name":{"display_name":"Simon S"}}`))
		default:
			http.Error(w, "unexpected", 500)
		}
	}))
	t.Cleanup(srv.Close)
	c := New(Config{})
	c.SetEndpoints(srv.URL+"/oauth2/token", srv.URL, srv.URL)
	return c
}

func TestExchangeOK(t *testing.T) {
	var form url.Values
	c := exchangeClient(t, allScopes, &form)
	l, err := c.Exchange(context.Background(), "k", "s", "GOOD")
	if err != nil || l.RefreshToken != "RT" || l.Account != "Simon S" {
		t.Fatalf("linked %+v err %v", l, err)
	}
	if form.Get("grant_type") != "authorization_code" {
		t.Errorf("grant_type = %q", form.Get("grant_type"))
	}
}

func TestExchangeErrorsCarryStep(t *testing.T) {
	cases := []struct {
		key, secret, code, scope, step, want string
	}{
		{"k", "s", "OLD", allScopes, "code", "Code abgelaufen"},
		{"k", "x", "GOOD", allScopes, "app", "App-Key oder App-Secret falsch"},
		{"k", "s", "GOOD", "account_info.read files.content.write", "app", "files.content.read, sharing.write, sharing.read"},
		{"", "s", "GOOD", allScopes, "app", "fehlen"},
		{"k", "s", "", allScopes, "code", "Code fehlt"},
	}
	for _, tc := range cases {
		c := exchangeClient(t, tc.scope, nil)
		_, err := c.Exchange(context.Background(), tc.key, tc.secret, tc.code)
		var le *LinkError
		if !errors.As(err, &le) || le.Step != tc.step || !strings.Contains(le.Msg, tc.want) {
			t.Errorf("%+v: err = %v", tc, err)
		}
	}
	c := New(Config{})
	c.SetEndpoints("http://127.0.0.1:1/oauth2/token", "http://127.0.0.1:1", "http://127.0.0.1:1")
	var le *LinkError
	if _, err := c.Exchange(context.Background(), "k", "s", "GOOD"); !errors.As(err, &le) || le.Step != "network" {
		t.Errorf("unerreichbar: %v", err)
	}
}
