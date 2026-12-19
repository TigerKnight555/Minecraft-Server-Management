package dropbox

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const allScopes = "account_info.read files.content.read files.content.write sharing.read sharing.write"

// checkClient baut einen Client gegen einen Fake mit frei wählbarer
// Token-Antwort; tokens zählt die Token-Abrufe.
func checkClient(t *testing.T, tokenStatus int, tokenBody string, tokens *int) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/oauth2/token"):
			*tokens++
			w.WriteHeader(tokenStatus)
			w.Write([]byte(tokenBody))
		case r.URL.Path == "/2/users/get_current_account":
			if r.Header.Get("Authorization") != "Bearer AT" {
				http.Error(w, "bad auth", 401)
				return
			}
			w.Write([]byte(`{"name":{"display_name":"Simon S"}}`))
		default:
			http.Error(w, "unexpected "+r.URL.Path, 500)
		}
	}))
	t.Cleanup(srv.Close)
	c := New(Config{AppKey: "k", AppSecret: "s", RefreshToken: "r"})
	c.SetEndpoints(srv.URL+"/oauth2/token", srv.URL, srv.URL)
	return c
}

func TestCheckOKBypassesCache(t *testing.T) {
	n := 0
	c := checkClient(t, 200, `{"access_token":"AT","expires_in":14400,"scope":"`+allScopes+`"}`, &n)
	for i := 0; i < 2; i++ {
		msg, err := c.Check(context.Background())
		if err != nil || !strings.Contains(msg, "Simon S") {
			t.Fatalf("msg %q err %v", msg, err)
		}
	}
	if n != 2 {
		t.Errorf("token abgerufen %d×, want 2 (Check umgeht den Cache)", n)
	}
	// der frische Token landet im Cache für Uploads
	if tok, err := c.token(context.Background()); err != nil || tok != "AT" || n != 2 {
		t.Errorf("token() = %q %v, abrufe %d", tok, err, n)
	}
}

func TestCheckMissingScopes(t *testing.T) {
	n := 0
	c := checkClient(t, 200, `{"access_token":"AT","expires_in":14400,"scope":"account_info.read files.content.write"}`, &n)
	_, err := c.Check(context.Background())
	if err == nil || !strings.Contains(err.Error(), "files.content.read, sharing.write, sharing.read") {
		t.Fatalf("err = %v", err)
	}
}

func TestCheckClassifiesTokenErrors(t *testing.T) {
	cases := []struct {
		status int
		body   string
		want   string
	}{
		{400, `{"error":"invalid_grant","error_description":"refresh token is invalid or revoked"}`, "Refresh-Token ungültig"},
		{400, `{"error":"invalid_client: Invalid client_id or client_secret"}`, "App-Key oder App-Secret falsch"},
		{401, `unauthorized`, "App-Key oder App-Secret falsch"},
		{500, `boom`, "500"},
	}
	for _, tc := range cases {
		n := 0
		c := checkClient(t, tc.status, tc.body, &n)
		if _, err := c.Check(context.Background()); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%d %s: err = %v, want %q", tc.status, tc.body, err, tc.want)
		}
	}
}

func TestCheckUnreachableAndUnconfigured(t *testing.T) {
	c := New(Config{AppKey: "k", AppSecret: "s", RefreshToken: "r"})
	c.SetEndpoints("http://127.0.0.1:1/oauth2/token", "http://127.0.0.1:1", "http://127.0.0.1:1")
	if _, err := c.Check(context.Background()); err == nil || !strings.Contains(err.Error(), "nicht erreichbar") {
		t.Errorf("unerreichbar: err = %v", err)
	}
	if _, err := New(Config{}).Check(context.Background()); err == nil || !strings.Contains(err.Error(), "nicht konfiguriert") {
		t.Errorf("leer: err = %v", err)
	}
}
