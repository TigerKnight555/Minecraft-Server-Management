package mcsettings

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Server-Bild: server-icon.png im Serverordner, in der Serverliste neben der
// Beschreibung. Minecraft nimmt nur PNG mit 64 × 64 Pixeln und liest die Datei
// einmal beim Start. Zuschneiden und Verkleinern macht der Browser.

const (
	iconFile = "server-icon.png"
	iconSize = 64
	// MaxIconBytes: 64 × 64 Pixel mit 16 Bit je Kanal sind höchstens 32 KiB.
	MaxIconBytes = 128 << 10
)

// Neue Datei mit Besitzer und Rechten von server.properties, sonst gehörte sie
// root und das Minecraft-Image oder das Backup käme später nicht heran.
const (
	iconScript = `N=/data/.msm-restore/` + iconFile + `.neu
rm -f "$N"
cp -p /data/server.properties "$N"
cat /job/` + iconFile + ` > "$N"
mv -f "$N" /data/` + iconFile + `
`
	iconRemoveScript = `rm -f /data/` + iconFile + `
`
)

// Icon describes the current picture.
type Icon struct {
	Version int64 `json:"version"`           // Änderungszeit, 0 = kein Bild
	Pending bool  `json:"pending,omitempty"` // gilt erst ab dem nächsten Start
}

func (s *Service) iconPath() string { return filepath.Join(s.World.DataDir, iconFile) }

func (s *Service) icon(ctx context.Context) Icon {
	info, err := os.Stat(s.iconPath())
	if err != nil {
		return Icon{}
	}
	det, err := s.World.Inspect(ctx)
	return Icon{
		Version: info.ModTime().UnixMilli(),
		Pending: err == nil && det.Running && info.ModTime().After(det.StartedAt),
	}
}

// IconPNG liefert das gespeicherte Bild (os.ErrNotExist, wenn keins da ist).
func (s *Service) IconPNG() ([]byte, error) {
	f, err := os.Open(s.iconPath())
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, 1<<20))
}

// SetIcon speichert ein neues Bild; leer = entfernen. Ohne Neustart.
func (s *Service) SetIcon(ctx context.Context, data []byte) error {
	if !s.World.Restore.Available() {
		return errors.New("dafür braucht MSM den Container mc-restore (Backups einrichten)")
	}
	script, what := iconRemoveScript, "Server-Bild entfernen"
	if len(data) > 0 {
		clean, err := cleanIcon(data)
		if err != nil {
			return err
		}
		data, script, what = clean, iconScript, "Server-Bild speichern"
	}
	env, err := s.env(ctx)
	if err != nil {
		return fmt.Errorf("der Minecraft-Container ist nicht lesbar: %w", err)
	}
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, "ICON="); ok && v != "" {
			return errors.New("das Server-Bild ist in der Docker-Konfiguration festgelegt (ICON)")
		}
	}
	end, err := s.begin()
	if err != nil {
		return err
	}
	defer end()
	s.setStep("Speichere das Server-Bild")
	if len(data) > 0 {
		if err := s.World.Restore.JobFile(iconFile, string(data)); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	return s.World.Restore.Script(ctx, script, what)
}

// cleanIcon prüft das Bild und schreibt es neu: So landen nur Bilddaten im
// Serverordner, keine Metadaten wie der Aufnahmeort.
func cleanIcon(data []byte) ([]byte, error) {
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, errors.New("das ist kein PNG-Bild")
	}
	if cfg.Width != iconSize || cfg.Height != iconSize {
		return nil, fmt.Errorf("das Bild muss %d × %d Pixel haben, nicht %d × %d", iconSize, iconSize, cfg.Width, cfg.Height)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, errors.New("das PNG-Bild ist beschädigt")
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
