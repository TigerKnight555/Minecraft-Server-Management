package backup

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// WorldCheck is what a restored world contains.
type WorldCheck struct {
	Regions int
	Players int
	Broken  []string // Weltdateien mit kaputtem Aufbau (relativ zur Welt)
}

// CheckWorld prüft, ob Minecraft mit dem Ordner etwas anfangen kann:
// level.dat lesbar, Region-Dateien vorhanden und heil aufgebaut. Dass jedes
// Byte dem Backup entspricht, hat vorher restic (--verify) geprüft; hier
// reichen deshalb Kopf und eine Stichprobe je Datei.
func CheckWorld(world string) (WorldCheck, error) {
	var out WorldCheck
	if err := checkLevelDat(filepath.Join(world, "level.dat")); err != nil {
		return out, fmt.Errorf("level.dat (Kopfdatei der Welt) ist nicht lesbar: %w", err)
	}
	err := filepath.WalkDir(world, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() || filepath.Ext(p) != ".mca" {
			return nil
		}
		out.Regions++
		if err := checkRegion(p); err != nil {
			rel, _ := filepath.Rel(world, p)
			out.Broken = append(out.Broken, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	if out.Regions == 0 {
		return out, fmt.Errorf("keine Weltdateien (.mca) gefunden")
	}
	for _, dir := range []string{"players/data", "playerdata"} {
		files, _ := filepath.Glob(filepath.Join(world, dir, "*.dat"))
		if out.Players = len(files); out.Players > 0 {
			break
		}
	}
	return out, nil
}

// checkNBT liest den Strom ganz (Prüfsumme!) und erwartet ein NBT-Compound.
func checkNBT(r io.Reader) error {
	first := make([]byte, 1)
	if _, err := io.ReadFull(r, first); err != nil {
		return err
	}
	if first[0] != 10 {
		return fmt.Errorf("kein Minecraft-Datenformat")
	}
	_, err := io.Copy(io.Discard, r)
	return err
}

func checkLevelDat(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	return checkNBT(z)
}

// checkRegion: Tabelle mit 1024 Einträgen (Sektor-Offset, Länge), je Chunk
// ein Kopf aus Länge und Kompressionsart. Der erste zlib-Chunk wird entpackt.
func checkRegion(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	size := info.Size()
	if size == 0 {
		return nil // legt Minecraft an, bevor der erste Chunk gespeichert wird
	}
	table := make([]byte, 4096)
	if _, err := io.ReadFull(f, table); err != nil || size < 8192 {
		return fmt.Errorf("zu kurz")
	}
	unpacked := false
	for i := 0; i < 4096; i += 4 {
		entry := binary.BigEndian.Uint32(table[i:])
		if entry == 0 {
			continue
		}
		start := int64(entry>>8) * 4096
		head := make([]byte, 5)
		if _, err := f.ReadAt(head, start); err != nil || start < 8192 {
			return fmt.Errorf("Chunk außerhalb der Datei")
		}
		n := int64(binary.BigEndian.Uint32(head))
		if n < 1 || start+4+n > size {
			return fmt.Errorf("Chunk abgeschnitten")
		}
		if head[4] != 2 || unpacked { // 2 = zlib; andere Arten nur strukturell
			continue
		}
		z, err := zlib.NewReader(io.NewSectionReader(f, start+5, n-1))
		if err != nil {
			return err
		}
		if err := checkNBT(z); err != nil {
			return err
		}
		unpacked = true
	}
	return nil
}

// WriteSampleWorld legt eine winzige gültige Welt an (Mock-Modus, Tests).
func WriteSampleWorld(world string) error {
	var gz, zl bytes.Buffer
	g := gzip.NewWriter(&gz)
	g.Write([]byte{10, 0, 0, 0})
	g.Close()
	z := zlib.NewWriter(&zl)
	z.Write([]byte{10, 0, 0, 0})
	z.Close()
	region := make([]byte, 8192, 9000)
	binary.BigEndian.PutUint32(region, 2<<8|1)
	region = binary.BigEndian.AppendUint32(region, uint32(zl.Len()+1))
	region = append(append(region, 2), zl.Bytes()...)
	for name, data := range map[string][]byte{
		"level.dat":        gz.Bytes(),
		"region/r.0.0.mca": region,
		"playerdata/" + strings.Repeat("0", 8) + "-0000-4000-8000-000000000001.dat": gz.Bytes(),
	} {
		p := filepath.Join(world, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			return err
		}
	}
	return nil
}
