package mcsettings_test

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func pngOf(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewNRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestIconSetAndRemove(t *testing.T) {
	g, ctx := newRig(t), context.Background()
	if ic := g.Status(ctx).Icon; ic.Version != 0 {
		t.Fatalf("Bild ohne Datei: %+v", ic)
	}
	if err := g.SetIcon(ctx, pngOf(t, 64, 64)); err != nil {
		t.Fatal(err)
	}
	if ic := g.Status(ctx).Icon; ic.Version == 0 || !ic.Pending {
		t.Errorf("nach dem Speichern: %+v", ic)
	}
	if b, err := g.IconPNG(); err != nil || !bytes.HasPrefix(b, []byte("\x89PNG")) {
		t.Errorf("Bild nicht lesbar: %v", err)
	}
	if g.starts != 0 || g.reserved.Load() || g.Active() {
		t.Error("Server neu gestartet oder Sperre nicht frei")
	}
	g.started = time.Now().Add(time.Minute)
	if ic := g.Status(ctx).Icon; ic.Pending {
		t.Error("gilt nach dem Neustart noch als offen")
	}
	if err := g.SetIcon(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := g.IconPNG(); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("nach dem Entfernen: %v", err)
	}
}

func TestIconRejects(t *testing.T) {
	g, ctx := newRig(t), context.Background()
	good := pngOf(t, 64, 64)
	for name, b := range map[string][]byte{"zu groß": pngOf(t, 65, 64), "kein PNG": []byte("GIF89a"), "abgeschnitten": good[:len(good)-30]} {
		if g.SetIcon(ctx, b) == nil {
			t.Errorf("%s angenommen", name)
		}
	}
	g.env = []string{"ICON=https://x.y/z.png"}
	if g.SetIcon(ctx, good) == nil {
		t.Error("trotz ICON in der Docker-Konfiguration angenommen")
	}
	g.env = nil
	g.reserved.Store(true)
	if g.SetIcon(ctx, good) == nil {
		t.Error("trotz Sperre angenommen")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(g.file), "server-icon.png")); err == nil {
		t.Error("Datei wurde geschrieben")
	}
}
