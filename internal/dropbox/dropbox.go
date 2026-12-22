// Package dropbox publishes the client pack (Phase 4.8): ZIP des kompletten
// Client-Profils → Dropbox (Upload-Session, gestreamt — das Container-FS ist
// read-only, es gibt kein Temp-File) → Shared Link → Discord-Embed.
// Auth: Scoped App + Refresh-Token; MSM holt sich Access-Tokens selbst.
package dropbox

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mrpack"
)

// Config holds the app credentials (alle aus der .env, nie im Repo).
type Config struct {
	AppKey       string
	AppSecret    string
	RefreshToken string
	// PKCE: Token stammt aus dem Verbindungs-Dialog und braucht kein
	// App-Secret (AppSecret ist dann leer).
	PKCE bool
}

func (c Config) Complete() bool {
	return c.AppKey != "" && c.RefreshToken != "" && (c.AppSecret != "" || c.PKCE)
}

type Client struct {
	cfg  func() Config // Provider: Einstellungen können sich zur Laufzeit ändern
	http *http.Client

	tokenURL   string // overridable in tests
	apiURL     string // api.dropboxapi.com base
	contentURL string // content.dropboxapi.com base

	mu          sync.Mutex
	accessToken string
	tokenUntil  time.Time
	tokenFor    Config // Credentials, für die der Access-Token gilt
}

// New wraps a fixed config (Tests, .env-only-Betrieb).
func New(cfg Config) *Client {
	return NewDynamic(func() Config { return cfg })
}

// NewDynamic reads the credentials via provider on every use — der
// Einstellungen-Tab kann sie ändern, ohne dass MSM neu starten muss.
func NewDynamic(cfg func() Config) *Client {
	return &Client{
		cfg:        cfg,
		http:       &http.Client{Timeout: 5 * time.Minute},
		tokenURL:   "https://api.dropbox.com/oauth2/token",
		apiURL:     "https://api.dropboxapi.com",
		contentURL: "https://content.dropboxapi.com",
	}
}

// Ready reports whether credentials are currently complete.
func (c *Client) Ready() bool { return c.cfg().Complete() }

// SetEndpoints overrides the upstream URLs (tests).
func (c *Client) SetEndpoints(token, api, content string) {
	c.tokenURL, c.apiURL, c.contentURL = token, api, content
}

// token returns a valid access token, refreshing it when needed. Ändern
// sich die Credentials (Einstellungen-Tab), wird der Cache verworfen.
func (c *Client) token(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cfg := c.cfg()
	if !cfg.Complete() {
		return "", errNotConfigured
	}
	if c.accessToken != "" && time.Now().Before(c.tokenUntil) && cfg == c.tokenFor {
		return c.accessToken, nil
	}
	tok, err := c.refreshLocked(ctx, cfg)
	if err != nil {
		return "", err
	}
	return tok.AccessToken, nil
}

var errNotConfigured = fmt.Errorf("dropbox nicht konfiguriert — im Einstellungen-Tab „Mit Dropbox verbinden“ klicken")

// tokenResponse ist die Antwort von /oauth2/token; Scope listet die Rechte
// des Tokens (leerzeichengetrennt).
type tokenResponse struct {
	AccessToken string `json:"access_token"`
	ExpiresIn   int    `json:"expires_in"`
	Scope       string `json:"scope"`
	// nur beim Code-Tausch gesetzt
	RefreshToken string `json:"refresh_token"`
}

// refreshLocked löst den Refresh-Token ein und legt den Access-Token in den
// Cache. c.mu muss gehalten werden.
func (c *Client) refreshLocked(ctx context.Context, cfg Config) (tokenResponse, error) {
	tok, err := c.refresh(ctx, cfg)
	if err != nil {
		return tok, err
	}
	c.accessToken = tok.AccessToken
	c.tokenFor = cfg
	c.tokenUntil = time.Now().Add(time.Duration(tok.ExpiresIn-60) * time.Second)
	return tok, nil
}

func (c *Client) refresh(ctx context.Context, cfg Config) (tokenResponse, error) {
	return c.postToken(ctx, cfg.AppKey, cfg.AppSecret, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {cfg.RefreshToken},
	})
}

// postToken ruft /oauth2/token auf — mit App-Secret per Basic-Auth, ohne
// (PKCE) nur mit client_id.
func (c *Client) postToken(ctx context.Context, appKey, appSecret string, form url.Values) (tokenResponse, error) {
	var tok tokenResponse
	if appSecret == "" {
		form.Set("client_id", appKey)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return tok, err
	}
	if appSecret != "" {
		req.SetBasicAuth(appKey, appSecret)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.http.Do(req)
	if err != nil {
		return tok, fmt.Errorf("dropbox token: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return tok, &tokenError{status: resp.StatusCode, msg: fmt.Sprintf("dropbox token: %s: %s", resp.Status, body), body: string(body)}
	}
	err = json.NewDecoder(resp.Body).Decode(&tok)
	return tok, err
}

// tokenError: Dropbox hat den Token-Tausch abgelehnt (Credentials falsch
// oder Refresh-Token widerrufen) — im Gegensatz zu Netzwerkfehlern.
type tokenError struct {
	status int
	msg    string
	body   string
}

func (e *tokenError) Error() string { return e.msg }

// RequiredScopes sind die Rechte, die Upload und Freigabe-Link brauchen.
var RequiredScopes = []string{"files.content.write", "files.content.read", "sharing.write", "sharing.read"}

// LinkError ist ein eingeordneter Verbindungsfehler; Step sagt dem
// Verbindungs-Dialog, wohin er zurückspringt: "app" (App-Key/Secret oder
// Rechte), "code" (Code abgelaufen/benutzt), "network" (nochmal versuchen).
type LinkError struct {
	Step string
	Msg  string
}

func (e *LinkError) Error() string { return e.Msg }

// classifyTokenErr übersetzt Fehler beim Token-Abruf. codeFlow: der Abruf
// tauschte einen Autorisierungs-Code (invalid_grant = Code), sonst einen
// Refresh-Token (invalid_grant = Token widerrufen).
func classifyTokenErr(err error, codeFlow bool) error {
	var te *tokenError
	switch {
	case errors.As(err, &te) && strings.Contains(te.body, "invalid_grant"):
		if codeFlow {
			return &LinkError{Step: "code", Msg: "Dieser Code gilt nicht (mehr) — bitte Dropbox noch einmal öffnen und den neuen Code einfügen"}
		}
		return &LinkError{Step: "code", Msg: "Refresh-Token ungültig oder widerrufen — bitte „Neu verbinden“ klicken"}
	case codeFlow && errors.As(err, &te) && (strings.Contains(te.body, "_client") || te.status == http.StatusUnauthorized):
		return &LinkError{Step: "app", Msg: "Dropbox erkennt die App nicht — App-Key prüfen. Stimmt er, muss in der Dropbox-App unter „Settings“ der Schalter „Allow public clients“ an sein"}
	case errors.As(err, &te) && (strings.Contains(te.body, "invalid_client") || te.status == http.StatusUnauthorized):
		return &LinkError{Step: "app", Msg: "App-Key oder App-Secret falsch — beide in der Dropbox-App unter „Settings“ nachsehen"}
	case errors.As(err, &te):
		return err
	default:
		return &LinkError{Step: "network", Msg: fmt.Sprintf("Dropbox nicht erreichbar: %v", err)}
	}
}

// missingScopes liefert die fehlenden Pflicht-Rechte (leer bei unbekanntem Scope).
func missingScopes(scope string) []string {
	if scope == "" {
		return nil
	}
	have := map[string]bool{}
	for _, s := range strings.Fields(scope) {
		have[s] = true
	}
	var missing []string
	for _, s := range RequiredScopes {
		if !have[s] {
			missing = append(missing, s)
		}
	}
	return missing
}

func scopeError(missing []string) error {
	return &LinkError{Step: "app", Msg: fmt.Sprintf("Der Dropbox-App fehlen Rechte: %s — unter „Permissions“ anhaken, „Submit“ klicken und danach neu freigeben", strings.Join(missing, ", "))}
}

// account fragt den Anzeigenamen des Kontos ab.
func (c *Client) account(ctx context.Context, accessToken string) (string, error) {
	var acc struct {
		Name struct {
			DisplayName string `json:"display_name"`
		} `json:"name"`
	}
	if err := c.api(ctx, accessToken, "/2/users/get_current_account", "null", &acc); err != nil {
		return "", fmt.Errorf("Dropbox-Konto nicht abfragbar: %w", err)
	}
	if acc.Name.DisplayName == "" {
		return "unbekannt", nil
	}
	return acc.Name.DisplayName, nil
}

// Check prüft die Verbindung ohne etwas hochzuladen: Refresh-Token frisch
// einlösen (am Cache vorbei — sonst ginge ein widerrufener Token bis zu 4 h
// als „ok" durch), Rechte des Tokens prüfen, Konto abfragen.
func (c *Client) Check(ctx context.Context) (string, error) {
	c.mu.Lock()
	cfg := c.cfg()
	if !cfg.Complete() {
		c.mu.Unlock()
		return "", errNotConfigured
	}
	tok, err := c.refreshLocked(ctx, cfg)
	c.mu.Unlock()
	if err != nil {
		return "", classifyTokenErr(err, false)
	}
	if m := missingScopes(tok.Scope); len(m) > 0 {
		return "", scopeError(m)
	}
	name, err := c.account(ctx, tok.AccessToken)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Verbunden mit Dropbox-Konto „%s“ — Rechte vollständig", name), nil
}

// Linked ist das Ergebnis einer erfolgreichen Verknüpfung.
type Linked struct {
	RefreshToken string
	Account      string
}

// AuthStart ist der Beginn einer Verknüpfung: Freigabe-Link und der
// PKCE-Verifier, der beim Einlösen des Codes wieder gebraucht wird.
type AuthStart struct {
	URL      string `json:"url"`
	Verifier string `json:"verifier"`
}

// StartAuth baut den Freigabe-Link. Dank PKCE braucht der Dialog kein
// App-Secret. Der Verifier entsteht hier und nicht im Browser: crypto.subtle
// gibt es dort nur über https, das Dashboard läuft über http://LAN-IP.
func StartAuth(appKey string) (AuthStart, error) {
	if !validAppKey(appKey) {
		return AuthStart{}, &LinkError{Step: "app", Msg: "Das ist kein App-Key — er besteht nur aus Kleinbuchstaben und Ziffern (Dropbox-App → „Settings“ → „App key“)"}
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return AuthStart{}, err
	}
	verifier := base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{
		"client_id":             {appKey},
		"response_type":         {"code"},
		"token_access_type":     {"offline"}, // Refresh-Token, läuft nicht ab
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
	}
	return AuthStart{URL: "https://www.dropbox.com/oauth2/authorize?" + q.Encode(), Verifier: verifier}, nil
}

func validAppKey(k string) bool {
	if len(k) < 8 || len(k) > 40 {
		return false
	}
	for _, r := range k {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

// Exchange tauscht den Code aus dem Freigabe-Link (StartAuth) gegen einen
// Refresh-Token, prüft die Rechte und löst den Token einmal probeweise ein.
// Speichert nichts und berührt den Token-Cache nicht.
func (c *Client) Exchange(ctx context.Context, appKey, verifier, code string) (Linked, error) {
	if code == "" || verifier == "" {
		return Linked{}, &LinkError{Step: "code", Msg: "Code fehlt — Dropbox öffnen, freigeben und den Code einfügen"}
	}
	tok, err := c.postToken(ctx, appKey, "", url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"code_verifier": {verifier},
	})
	if err != nil {
		return Linked{}, classifyTokenErr(err, true)
	}
	if m := missingScopes(tok.Scope); len(m) > 0 {
		return Linked{}, scopeError(m)
	}
	// Ab hier ist der Code verbraucht: jeder Fehler braucht einen neuen.
	if tok.RefreshToken == "" {
		return Linked{}, &LinkError{Step: "code", Msg: "Dropbox hat keinen dauerhaften Zugang geliefert — bitte noch einmal freigeben"}
	}
	if _, err := c.refresh(ctx, Config{AppKey: appKey, RefreshToken: tok.RefreshToken, PKCE: true}); err != nil {
		return Linked{}, &LinkError{Step: "code", Msg: fmt.Sprintf("Probeabruf mit dem neuen Zugang gescheitert, bitte noch einmal freigeben (%v)", err)}
	}
	// Der Name ist nur Anzeige — ohne ihn ist die Verbindung trotzdem gut
	name, err := c.account(ctx, tok.AccessToken)
	if err != nil {
		name = "unbekannt"
	}
	return Linked{RefreshToken: tok.RefreshToken, Account: name}, nil
}

const chunkSize = 8 << 20 // 8 MiB pro Session-Append

// Upload streams r to the given Dropbox path via an upload session
// (funktioniert für jede Größe, Pflicht ab 150 MB).
func (c *Client) Upload(ctx context.Context, path string, r io.Reader) error {
	tok, err := c.token(ctx)
	if err != nil {
		return err
	}
	// Session starten
	var start struct {
		SessionID string `json:"session_id"`
	}
	if err := c.content(ctx, tok, "/2/files/upload_session/start", `{"close":false}`, nil, &start); err != nil {
		return fmt.Errorf("upload start: %w", err)
	}
	buf := make([]byte, chunkSize)
	offset := int64(0)
	for {
		n, readErr := io.ReadFull(r, buf)
		if n > 0 {
			arg := fmt.Sprintf(`{"cursor":{"session_id":%q,"offset":%d},"close":false}`, start.SessionID, offset)
			if err := c.content(ctx, tok, "/2/files/upload_session/append_v2", arg, bytes.NewReader(buf[:n]), nil); err != nil {
				return fmt.Errorf("upload append @%d: %w", offset, err)
			}
			offset += int64(n)
		}
		if readErr == io.EOF || readErr == io.ErrUnexpectedEOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	arg := fmt.Sprintf(`{"cursor":{"session_id":%q,"offset":%d},"commit":{"path":%q,"mode":"overwrite"}}`,
		start.SessionID, offset, path)
	if err := c.content(ctx, tok, "/2/files/upload_session/finish", arg, nil, nil); err != nil {
		return fmt.Errorf("upload finish: %w", err)
	}
	return nil
}

// ShareLink returns a public link for path (existierender Link wird
// wiederverwendet — Dropbox liefert sonst 409 shared_link_already_exists).
func (c *Client) ShareLink(ctx context.Context, path string) (string, error) {
	tok, err := c.token(ctx)
	if err != nil {
		return "", err
	}
	var created struct {
		URL string `json:"url"`
	}
	err = c.api(ctx, tok, "/2/sharing/create_shared_link_with_settings",
		fmt.Sprintf(`{"path":%q}`, path), &created)
	if err == nil {
		return created.URL, nil
	}
	if !strings.Contains(err.Error(), "shared_link_already_exists") {
		return "", err
	}
	var list struct {
		Links []struct {
			URL string `json:"url"`
		} `json:"links"`
	}
	if err := c.api(ctx, tok, "/2/sharing/list_shared_links",
		fmt.Sprintf(`{"path":%q,"direct_only":true}`, path), &list); err != nil {
		return "", err
	}
	if len(list.Links) == 0 {
		return "", fmt.Errorf("kein shared link für %s", path)
	}
	return list.Links[0].URL, nil
}

// api posts a JSON RPC call to api.dropboxapi.com.
func (c *Client) api(ctx context.Context, tok, endpoint, body string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.apiURL+endpoint, strings.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return apiError(endpoint, resp.Status, raw)
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

// apiError formats a Dropbox error; missing_scope bekommt einen Klartext-
// Hinweis — häufigster Einrichtungsfehler: Rechte erst NACH dem Autorisieren
// gesetzt, der Token hat dann nur account_info.read.
func apiError(endpoint, status string, raw []byte) error {
	if bytes.Contains(raw, []byte("missing_scope")) {
		return fmt.Errorf("Dropbox-Token fehlen Rechte (missing_scope) — in der Dropbox-App unter „Permissions“ files.content.write, files.content.read, sharing.write und sharing.read setzen, „Submit“ klicken, dann neu autorisieren und den neuen Refresh-Token eintragen (Einstellungen-Tab → „Neu verbinden“). Dropbox meldet: %s", raw)
	}
	return fmt.Errorf("dropbox %s: %s: %s", endpoint, status, raw)
}

// content posts to content.dropboxapi.com with the API arg header.
func (c *Client) content(ctx context.Context, tok, endpoint, apiArg string, body io.Reader, out any) error {
	if body == nil {
		body = bytes.NewReader(nil)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.contentURL+endpoint, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Dropbox-API-Arg", apiArg)
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return apiError(endpoint, resp.Status, raw)
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

// ZipDirs streams the given category dirs as one ZIP into w. Pfade im
// Archiv: <category>/<datei> — genau die Struktur, die Spieler in ihren
// .minecraft-Ordner entpacken.
func ZipDirs(w io.Writer, dirs map[string]string) (int, error) {
	zw := zip.NewWriter(w)
	n, err := zipDirsInto(zw, dirs)
	if err != nil {
		return n, err
	}
	return n, zw.Close()
}

// zipAll zips the category dirs plus extra files (Pfade relativ zu root,
// z. B. freigegebene Configs des Basis-Modpacks).
func zipAll(w io.Writer, dirs map[string]string, root string, extra []string) (int, error) {
	zw := zip.NewWriter(w)
	files, err := zipDirsInto(zw, dirs)
	if err != nil {
		return files, err
	}
	for _, rel := range extra {
		if !mrpack.ValidPath(rel) {
			continue
		}
		full := filepath.Join(root, filepath.FromSlash(rel))
		if info, err := os.Lstat(full); err != nil || !info.Mode().IsRegular() {
			continue // weg, Verzeichnis oder Symlink — nicht fatal, nicht packen
		}
		f, err := os.Open(full)
		if err != nil {
			continue // Datei inzwischen weg — nicht fatal
		}
		dst, err := zw.Create(rel)
		if err == nil {
			_, err = io.Copy(dst, f)
		}
		f.Close()
		if err != nil {
			return files, err
		}
		files++
	}
	return files, zw.Close()
}

func zipDirsInto(zw *zip.Writer, dirs map[string]string) (files int, err error) {
	// deterministische Reihenfolge
	var cats []string
	for c := range dirs {
		cats = append(cats, c)
	}
	sortStrings(cats)
	for _, cat := range cats {
		entries, err := os.ReadDir(dirs[cat])
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return files, err
		}
		for _, e := range entries {
			if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			f, err := os.Open(filepath.Join(dirs[cat], e.Name()))
			if err != nil {
				return files, err
			}
			// Store statt Deflate: JARs/ZIPs sind schon komprimiert
			hdr := &zip.FileHeader{Name: cat + "/" + e.Name(), Method: zip.Store}
			if info, err := e.Info(); err == nil {
				hdr.Modified = info.ModTime()
			}
			dst, err := zw.CreateHeader(hdr)
			if err == nil {
				_, err = io.Copy(dst, f)
			}
			f.Close()
			if err != nil {
				return files, err
			}
			files++
		}
	}
	return files, nil
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}
