package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/dropbox"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/modpack"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/modrinth"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/mods"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/packpub"
)

// startPacks: Versand des Client-Pakets über Dropbox und Modrinth.
func (a *app) startPacks() {
	ctx := a.ctx
	// Dropbox (Phase 4.8): Client liest die Credentials dynamisch aus dem
	// Einstellungen-Store (.env als Fallback) — konfigurierbar im Dashboard.
	a.dbx = dropbox.NewDynamic(a.cfg.DropboxConfig)
	for _, p := range a.modProfiles {
		if p.Name == mods.ProfileClient {
			a.clientDirs = p.Dirs
		}
	}
	// Modrinth-Modpack (zweiter Versandweg): nur mit echtem Modrinth-Client,
	// im Mock-Modus bleibt der Kanal aus
	if mrc, ok := a.modAPI.(*modrinth.Client); ok && a.clientDirs != nil {
		a.mpChannel = modpack.New(mrc, a.cfg.ModrinthConfig, a.clientDirs, a.mcDataDir,
			func() string { return a.mcState().Version }, a.kvGet, a.kvSet, a.log)
	}
	var bpRoot string
	bpConfigs := func() []string { return nil }
	bpContent := func() map[string]bool { return nil }
	if a.bp != nil {
		bpRoot = a.bp.Root()
		bpConfigs = a.bp.WrittenConfigs
		bpContent = a.bp.OverrideFiles
		if a.mpChannel != nil {
			a.mpChannel.SetBasepack(bpRoot, a.bp.WrittenConfigs, a.bp.IndexFiles)
		}
	}
	channels := []packpub.Channel{dropbox.Channel{C: a.dbx, Dirs: a.clientDirs, Root: bpRoot, Extra: bpConfigs}}
	if a.mpChannel != nil {
		channels = append(channels, a.mpChannel)
	}
	// Versandwege für das Client-Paket (packpub): Dropbox und Modrinth; jeder
	// Kanal merkt sich seinen zuletzt verschickten Stand selbst
	a.packs = packpub.New(func() string { return packFingerprint(a.clientDirs, bpRoot, bpConfigs(), bpContent()) }, a.kvGet, a.kvSet, a.bus, a.log, channels...)
	if a.upgrader != nil && a.clientDirs != nil {
		// nach dem Ein-Klick-MC-Update das Client-Paket verteilen — nur wenn
		// ein Versandweg eingerichtet ist. published=true nur, wenn wirklich
		// eine 📦-Meldung kam (sonst kein „Download-Link findet ihr …").
		a.upgrader.Publish = func(ctx context.Context) (bool, error) {
			if !a.packs.Ready("") || !a.cfg.AutoPublish() {
				return false, nil // Feature aus oder Autoversand abgeschaltet — kein Fehler
			}
			return a.runPack(ctx, nil, false)
		}
	}
	// Autoversand nach Neustart nur, wenn nicht abgeschaltet (Einstellungen);
	// sonst „Das neue Mod-Paket verteilt der Admin." und der Knopf im Mods-Tab
	a.news.SetPublisher(func() bool { return a.packs.Ready("") && a.cfg.AutoPublish() }, func(ctx context.Context) error {
		return a.publishPack(ctx, nil, false)
	})
	if a.clientDirs != nil {
		a.news.SetFingerprint(func() string { return packFingerprint(a.clientDirs, bpRoot, bpConfigs(), bpContent()) })
	}
	a.news.SetBusy(a.upgradeActive)
	go a.news.Run(ctx)
}

// runPack ist der einzige Weg zum Paket-Versand (Button, MC-Update,
// Mod-Neuigkeiten); announced = eine 📦-Meldung ging an die Spieler.
// „Paket veraltet" wird erst gelöscht, wenn JEDER eingerichtete Kanal den
// aktuellen Stand hat (packs.Current) — egal ob dieser Lauf alle Kanäle
// oder nur einen (Knopf ?channel=…) betraf. Ein gescheiterter Kanal wird
// beim nächsten Neustart nachgeholt, aktuelle überspringt packpub.
func (a *app) runPack(ctx context.Context, channels []string, force bool) (bool, error) {
	if a.clientDirs == nil {
		return false, fmt.Errorf("kein Client-Profil konfiguriert")
	}
	gen := a.news.BeginPublish()
	announced, err := a.packs.RunReport(ctx, channels, force)
	if err != nil {
		return announced, err
	}
	if a.packs.Current() {
		a.news.Published(gen)
	}
	return announced, nil
}

func (a *app) publishPack(ctx context.Context, channels []string, force bool) error {
	_, err := a.runPack(ctx, channels, force)
	return err
}

// hashCache keeps content hashes of pack files per path; ein Eintrag gilt,
// solange Größe und Änderungszeit gleich sind (Fingerprint läuft oft).
var hashCache = struct {
	sync.Mutex
	m map[string]cachedHash
}{m: map[string]cachedHash{}}

type cachedHash struct {
	size  int64
	mtime time.Time
	hash  string
}

// contentHash returns a short sha256 of the file (gestreamt, gecacht).
func contentHash(full string, info os.FileInfo) (string, bool) {
	hashCache.Lock()
	c, ok := hashCache.m[full]
	hashCache.Unlock()
	if ok && c.size == info.Size() && c.mtime.Equal(info.ModTime()) {
		return c.hash, true
	}
	f, err := os.Open(full)
	if err != nil {
		return "", false
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", false
	}
	sum := fmt.Sprintf("%x", h.Sum(nil)[:8])
	hashCache.Lock()
	hashCache.m[full] = cachedHash{size: info.Size(), mtime: info.ModTime(), hash: sum}
	hashCache.Unlock()
	return sum, true
}

// packFingerprint hashes the client pack listing (Kategorie, Name, Größe).
// Reicht, um „inhaltlich wie zuletzt verschickt" zu erkennen, ohne alle
// Dateien zu lesen. Dateien in content ("<Kategorie>/<Datei>", mitgelieferte
// Basis-Pack-Dateien mit gleichbleibendem Namen) gehen mit Inhalts-Hash ein.
func packFingerprint(dirs map[string]string, root string, extra []string, content map[string]bool) string {
	var lines []string
	for cat, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			info, err := e.Info()
			if err != nil {
				continue
			}
			line := fmt.Sprintf("%s/%s/%d", cat, e.Name(), info.Size())
			if content[cat+"/"+e.Name()] && info.Mode().IsRegular() {
				if h, ok := contentHash(filepath.Join(dir, e.Name()), info); ok {
					line += "/" + h
				}
			}
			lines = append(lines, line)
		}
	}
	for _, rel := range extra {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if info, err := os.Lstat(full); err != nil || !info.Mode().IsRegular() {
			continue
		}
		b, err := os.ReadFile(full)
		if err != nil {
			continue
		}
		h := sha256.Sum256(b)
		lines = append(lines, fmt.Sprintf("extra/%s/%d/%x", rel, len(b), h[:8]))
	}
	sort.Strings(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}
