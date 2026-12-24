// Package mock provides fake implementations of every collector dependency.
// They serve two purposes: unit tests, and the --mock flag which runs the
// full app locally without Docker or a Minecraft server.
package mock

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/TigerKnight555/Minecraft-Server-Management/internal/backup"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/collector"
	"github.com/TigerKnight555/Minecraft-Server-Management/internal/storage"
)

type Docker struct {
	start   time.Time
	mu      sync.Mutex
	Actions []string
	JobDir  string        // Job-Verzeichnis von mc-restore; daneben liegt data/world
	Delay   time.Duration // so lange „dauert" das Holen einer Welt
	MCLog   string        // Log von mc-fabric
	Crashes int           // so oft hat Docker mc-fabric neu gestartet
	Waiting bool          // Docker wartet vor dem nächsten Startversuch
}

func NewDocker() *Docker {
	return &Docker{start: time.Now(), JobDir: filepath.Join(os.TempDir(), "msm-mock"), Delay: 3 * time.Second}
}

func (d *Docker) ListContainers(context.Context) ([]collector.Container, error) {
	state := "running"
	if d.Waiting {
		state = "restarting"
	}
	return []collector.Container{
		{ID: "aaaa000000000000", Name: "mc-fabric", Image: "itzg/minecraft-server", State: state, Status: "Up 3 days"},
		{ID: "bbbb000000000000", Name: "webseite", Image: "nginx:alpine", State: "running", Status: "Up 3 days (healthy)"},
		{ID: "cccc000000000000", Name: "msm", Image: "msm:dev", State: "running", Status: "Up 10 minutes"},
		{ID: "eeee000000000000", Name: "mc-backup2", Image: "restic/restic", State: "exited", Status: "Exited (0) 8 hours ago"},
		{ID: "dddd000000000000", Name: "mc-backup", Image: "restic/restic", State: "exited", Status: "Exited (0) 8 hours ago"},
		{ID: "mc-restore", Name: "mc-restore", Image: "restic/restic", State: "exited", Status: "Exited (0) 8 hours ago"},
		{ID: "mc-restore2", Name: "mc-restore2", Image: "restic/restic", State: "exited", Status: "Exited (0) 8 hours ago"},
	}, nil
}

// InspectContainer pretends a started job container finished successfully a
// moment later — enough for the backup runner's supervision loop.
func (d *Docker) InspectContainer(_ context.Context, id string) (collector.ContainerDetail, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if strings.HasPrefix(id, "aaaa") { // Minecraft läuft, bis es jemand stoppt
		running := true
		for _, a := range d.Actions {
			if strings.HasSuffix(a, ":"+id) {
				running = a != "stop:"+id
			}
		}
		return collector.ContainerDetail{Running: running, StartedAt: d.start, RestartCount: d.Crashes, Env: []string{"VIEW_DISTANCE=10", "RCON_PASSWORD=mock-rcon"}}, nil
	}
	for i := len(d.Actions) - 1; i >= 0; i-- {
		if d.Actions[i] == "start:"+id {
			return collector.ContainerDetail{
				Running: false, ExitCode: 0,
				StartedAt: d.start, FinishedAt: time.Now(),
			}, nil
		}
	}
	return collector.ContainerDetail{Running: false, ExitCode: 0}, nil
}

// LogsSince liefert für mc-fabric MCLog.
func (d *Docker) LogsSince(ctx context.Context, id string, _ time.Time, tail int) (string, error) {
	if strings.HasPrefix(id, "aaaa") {
		return d.MCLog, nil
	}
	return d.TailLogs(ctx, id, tail)
}

func (d *Docker) TailLogs(_ context.Context, id string, _ int) (string, error) {
	if id == "mc-restore" || id == "mc-restore2" {
		// Restore-Test: legt wie der echte Container den Testordner an
		job := d.JobDir
		script, _ := os.ReadFile(filepath.Join(job, map[string]string{"mc-restore": "run.sh", "mc-restore2": "run2.sh"}[id]))
		if handled, err := d.propsJob(string(script)); handled {
			return fakeRestoreLog(), err
		}
		if handled, err := d.worldJob(string(script)); handled {
			return fakeRestoreLog(), err
		}
		if strings.Contains(string(script), "--verify") {
			time.Sleep(3 * time.Second)
			if err := backup.WriteSampleWorld(filepath.Join(job, "test", "data", "world")); err != nil {
				return "", err
			}
		} else if strings.Contains(string(script), "rm -rf /data/.msm-restore/test") {
			os.RemoveAll(filepath.Join(job, "test"))
		}
		return fakeRestoreLog(), nil
	}
	return "processed 1234 files, 5.6 GiB in 0:42\nAdded to the repository: 120 MiB\nsnapshot ab12cd34 saved\nmsm-sicherung: 0\n", nil
}

// propsJob spielt die Skripte von mcsettings nach.
func (d *Docker) propsJob(script string) (bool, error) {
	if icon := filepath.Join(d.JobDir, "data", "server-icon.png"); strings.Contains(script, "cat /job/server-icon.png") {
		b, err := os.ReadFile(filepath.Join(d.JobDir, "server-icon.png"))
		if err != nil {
			return true, err
		}
		return true, os.WriteFile(icon, b, 0o644)
	} else if strings.Contains(script, "rm -f /data/server-icon.png") {
		return true, os.Remove(icon)
	}
	if !strings.Contains(script, "server.properties") {
		return false, nil
	}
	file, prev := filepath.Join(d.JobDir, "data", "server.properties"), filepath.Join(d.JobDir, "server.properties.vorher")
	if strings.Contains(script, "cat /data/.msm-restore/server.properties.vorher") {
		return true, os.Rename(prev, file)
	}
	old, err := os.ReadFile(file)
	if err != nil {
		return true, err
	}
	patch, err := os.ReadFile(filepath.Join(d.JobDir, "server-einstellungen.txt"))
	if err != nil {
		return true, err
	}
	lines := strings.Split(strings.TrimSpace(string(patch)), "\n")
	for _, l := range strings.Split(strings.TrimSpace(string(old)), "\n") {
		k, _, _ := strings.Cut(l, "=")
		if !strings.Contains("\n"+string(patch), "\n"+k+"=") {
			lines = append(lines, l)
		}
	}
	if err := os.WriteFile(prev, old, 0o644); err != nil {
		return true, err
	}
	return true, os.WriteFile(file, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

// worldJob spielt die Skripte von backup.World mit echten Ordnern nach.
func (d *Docker) worldJob(script string) (bool, error) {
	world := filepath.Join(d.JobDir, "data", "world")
	fresh, prev := filepath.Join(d.JobDir, "welt-neu"), filepath.Join(d.JobDir, "welt-vorher")
	switch {
	case strings.Contains(script, "--include /data/world --verify"):
		time.Sleep(d.Delay)
		return true, backup.WriteSampleWorld(filepath.Join(fresh, "data", "world"))
	case strings.Contains(script, `mv /data/world "$O"`):
		if err := os.Rename(world, prev); err != nil {
			return true, err
		}
		if err := os.Rename(filepath.Join(fresh, "data", "world"), world); err != nil {
			return true, err
		}
		return true, os.RemoveAll(fresh)
	case strings.Contains(script, `mv "$O" /data/world`):
		os.RemoveAll(fresh)
		if err := os.Rename(world, fresh); err != nil && !os.IsNotExist(err) {
			return true, err
		}
		if err := os.Rename(prev, world); err != nil {
			return true, err
		}
		return true, os.RemoveAll(fresh)
	case strings.Contains(script, "rm -rf /data/.msm-restore/welt-vorher"):
		return true, os.RemoveAll(prev)
	case strings.Contains(script, "rm -rf /data/.msm-restore/welt-neu"):
		return true, os.RemoveAll(fresh)
	}
	return false, nil
}

func (d *Docker) ContainerStats(_ context.Context, id string) (collector.ContainerStats, error) {
	t := time.Since(d.start).Seconds()
	wobble := math.Sin(t/30) * 0.5
	st := collector.ContainerStats{ID: id, Time: time.Now()}
	switch id[:4] {
	case "aaaa":
		st.CPUPercent = 35 + wobble*20 + rand.Float64()*5
		st.MemUsage = uint64((9.5 + wobble) * 1024 * 1024 * 1024)
		st.MemLimit = 12 * 1024 * 1024 * 1024
	case "bbbb":
		st.CPUPercent = 0.5 + rand.Float64()
		st.MemUsage = 48 * 1024 * 1024
		st.MemLimit = 256 * 1024 * 1024
	default:
		st.CPUPercent = 0.3 + rand.Float64()*0.2
		st.MemUsage = 42 * 1024 * 1024
		st.MemLimit = 200 * 1024 * 1024
	}
	return st, nil
}

// Actions records lifecycle calls so tests can assert them; mock mode just
// pretends everything worked.
func (d *Docker) StartContainer(_ context.Context, id string) error {
	d.recordAction("start", id)
	return nil
}

func (d *Docker) StopContainer(_ context.Context, id string) error {
	d.recordAction("stop", id)
	return nil
}

func (d *Docker) RestartContainer(_ context.Context, id string) error {
	d.recordAction("restart", id)
	return nil
}

func (d *Docker) recordAction(action, id string) {
	d.mu.Lock()
	d.Actions = append(d.Actions, action+":"+id)
	d.mu.Unlock()
}

// ActionLog returns recorded lifecycle calls (for tests).
func (d *Docker) ActionLog() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.Actions...)
}

func (d *Docker) StreamLogs(ctx context.Context, id string, tail int) (io.ReadCloser, error) {
	pr, pw := io.Pipe()
	go func() {
		defer pw.Close()
		lines := []string{
			"[Server thread/INFO]: Preparing spawn area: 97%%",
			"[Server thread/INFO]: Done (12.345s)! For help, type \"help\"",
			"[Server thread/INFO]: Steve joined the game",
			"[Server thread/INFO]: <Steve> hallo zusammen",
			"[Server thread/INFO]: Saving the game (this may take a moment!)",
			"[Server thread/INFO]: Saved the game",
		}
		i := 0
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(1500 * time.Millisecond):
				line := fmt.Sprintf("[%s] %s\n", time.Now().Format("15:04:05"), lines[i%len(lines)])
				if _, err := pw.Write([]byte(line)); err != nil {
					return
				}
				i++
			}
		}
	}()
	return pr, nil
}

type MC struct{ start time.Time }

func NewMC() *MC { return &MC{start: time.Now()} }

func (m *MC) Status(context.Context) (collector.MCStatus, error) {
	players := []string{"Steve", "Alex", "TigerKnight555"}
	n := 1 + int(time.Since(m.start).Minutes())%3
	return collector.MCStatus{
		Time:          time.Now(),
		Online:        true,
		Version:       "1.21.1",
		MOTD:          "MSM Mock Server",
		PlayersOnline: n,
		PlayersMax:    20,
		Players:       players[:n],
		TPS:           19.5 + rand.Float64()*0.5,
		MSPT:          3.0 + rand.Float64()*4,
	}, nil
}

type RCON struct {
	DataDir string // hier liegen whitelist.json & Co. ("" = keine Listen)
	kicked  map[string]bool
	rules   map[string]string
	mu      sync.Mutex
	history []string
}

func NewRCON() *RCON {
	return &RCON{rules: map[string]string{"difficulty": "easy", "players_sleeping_percentage": "100"}}
}

func (r *RCON) Exec(_ context.Context, command string) (string, error) {
	r.mu.Lock()
	r.history = append(r.history, command)
	r.mu.Unlock()
	if out, ok := r.players(command); ok {
		return out, nil
	}
	if out, ok := r.setting(command); ok {
		return out, nil
	}
	switch {
	case command == "list":
		return "There are 2 of a max of 20 players online: Steve, Alex", nil
	case strings.HasPrefix(command, "spark tps"):
		return "TPS from last 5s, 10s, 1m, 5m, 15m: 19.8, 19.9, 20.0, 20.0, 20.0\n" +
			"Tick durations (min/med/95%ile/max ms) from last 10s, 1m: 1.2/3.4/8.1/40.2; 1.0/3.2/7.9/45.0", nil
	default:
		return "Executed: " + command, nil
	}
}

// players spielt die Spielerbefehle nach (Antworten von Minecraft 26.3).
func (r *RCON) players(command string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.DataDir == "" {
		return "", false
	}
	if command == "list" {
		var on []string
		for _, n := range []string{"Steve", "Alex"} {
			if !r.kicked[n] {
				on = append(on, n)
			}
		}
		return fmt.Sprintf("There are %d of a max of 20 players online: %s", len(on), strings.Join(on, ", ")), true
	}
	if on := command == "whitelist on"; on || command == "whitelist off" {
		path := filepath.Join(r.DataDir, "server.properties")
		data, _ := os.ReadFile(path)
		text := strings.ReplaceAll(string(data), fmt.Sprintf("white-list=%t\n", !on), "")
		if !strings.Contains(text, "white-list=") {
			text += fmt.Sprintf("white-list=%t\n", on)
		}
		os.WriteFile(path, []byte(text), 0o644)
		return "Whitelist is now turned on/off", true
	}
	command = strings.Replace(command, "whitelist ", "whitelist-", 1)
	f := strings.SplitN(command, " ", 3)
	if len(f) < 2 {
		return "", false
	}
	verb, name := f[0], f[1]
	if verb == "kick" {
		if r.kicked == nil {
			r.kicked = map[string]bool{}
		}
		if r.kicked[name] || name != "Steve" && name != "Alex" {
			return "No player was found", true
		}
		r.kicked[name] = true
		return "Kicked " + name + ": Kicked by an operator", true
	}
	file, ok := map[string]string{"whitelist-add": "whitelist", "whitelist-remove": "whitelist", "op": "ops", "deop": "ops",
		"ban": "banned-players", "pardon": "banned-players"}[verb]
	if !ok {
		return "", false
	}
	if strings.HasPrefix(name, "Gibtsnicht") {
		return "That player does not exist", true
	}
	path := filepath.Join(r.DataDir, file+".json")
	var list, keep []map[string]string
	data, _ := os.ReadFile(path)
	json.Unmarshal(data, &list)
	for _, e := range list {
		if !strings.EqualFold(e["name"], name) {
			keep = append(keep, e)
		}
	}
	if verb == "whitelist-add" || verb == "op" || verb == "ban" {
		id, ok := map[string]string{"Steve": "069a79f4-44e9-4726-a5be-fca90e38aaf5", "Alex": "853c80ef-3c37-49fd-aa49-938b674adae6"}[name]
		if !ok {
			id = fmt.Sprintf("%08x-0000-4000-8000-000000000000", crc32.ChecksumIEEE([]byte(name)))
		}
		e := map[string]string{"uuid": id, "name": name}
		if verb == "ban" {
			e["reason"] = "Banned by an operator."
			if len(f) == 3 {
				e["reason"] = f[2]
			}
		}
		keep = append(keep, e)
	}
	data, _ = json.Marshal(keep)
	os.WriteFile(path, data, 0o644)
	return "Done " + command, true
}

// setting spielt /difficulty und /gamerule von Minecraft 26.3 nach.
func (r *RCON) setting(command string) (string, bool) {
	f := strings.Fields(command)
	if len(f) == 0 || f[0] != "difficulty" && (f[0] != "gamerule" || len(f) < 2) {
		return "", false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if f[0] == "difficulty" {
		if len(f) > 1 {
			r.rules["difficulty"] = f[1]
			return "The difficulty has been set to " + f[1], true
		}
		return "The difficulty is " + r.rules["difficulty"], true
	}
	name, now := strings.TrimPrefix(f[1], "minecraft:"), "currently"
	if len(f) > 2 {
		r.rules[name], now = f[2], "now"
	}
	v := r.rules[name]
	if v == "" {
		v = "true"
	}
	return "Game rule " + name + " is " + now + " set to " + v, true
}

// Commands returns all commands executed so far (for tests).
func (r *RCON) Commands() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.history...)
}

type Host struct{ start time.Time }

func NewHost() *Host { return &Host{start: time.Now()} }

func (h *Host) Sample(context.Context) (collector.HostSample, error) {
	t := time.Since(h.start).Seconds()
	return collector.HostSample{
		Time:       time.Now(),
		CPUPercent: 40 + math.Sin(t/45)*15 + rand.Float64()*5,
		MemTotal:   16 * 1024 * 1024 * 1024,
		MemUsed:    uint64((11.5 + math.Sin(t/60)) * 1024 * 1024 * 1024),
		Load1:      1.2 + rand.Float64()*0.3,
		Load5:      1.1,
		Load15:     0.9,
		DiskTotal:  500 * 1024 * 1024 * 1024,
		DiskUsed:   320 * 1024 * 1024 * 1024,
		UptimeSec:  uint64(86400*3 + int(t)),
		NASOnline:  true,
	}, nil
}

type WAN struct{}

func NewWAN() *WAN { return &WAN{} }

func (w *WAN) Check(context.Context) (collector.WANSample, error) {
	mk := func(target string, base float64) collector.PingResult {
		return collector.PingResult{
			Target: target, Reached: true,
			RTTMs:    base + rand.Float64()*5,
			JitterMs: rand.Float64() * 2,
			LossPct:  0,
		}
	}
	return collector.WANSample{
		Time: time.Now(),
		Targets: []collector.PingResult{
			mk("1.1.1.1", 12), mk("9.9.9.9", 18), mk("192.168.1.1", 0.6),
		},
	}, nil
}

// Store is an in-memory Store + AdminStore for tests and mock mode.
type Store struct {
	mu       sync.Mutex
	Samples  []collector.Sample
	AuditLog []storage.AuditEntry
	Routines []storage.Routine
	Runs     []storage.RoutineRun
	Desired  map[string]string
	Windows  []storage.MaintenanceWindow
	nextID   int64
}

func NewStore() *Store { return &Store{nextID: 1} }

func (s *Store) Audit(_ context.Context, action, detail string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.AuditLog = append(s.AuditLog, storage.AuditEntry{
		ID: int64(len(s.AuditLog) + 1), Time: time.Now(), Action: action, Detail: detail,
	})
	return nil
}

func (s *Store) RecentAudit(_ context.Context, before int64, limit int) ([]storage.AuditEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := append([]storage.AuditEntry(nil), s.AuditLog...)
	if before > 0 { // IDs sind fortlaufend ab 1
		out = out[:min(int(before-1), len(out))]
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *Store) ListRoutines(_ context.Context) ([]storage.Routine, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]storage.Routine(nil), s.Routines...), nil
}

func (s *Store) GetRoutine(_ context.Context, id int64) (storage.Routine, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.Routines {
		if r.ID == id {
			return r, nil
		}
	}
	return storage.Routine{}, sql.ErrNoRows
}

func (s *Store) CreateRoutine(_ context.Context, r storage.Routine) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r.ID = s.nextID
	s.nextID++
	s.Routines = append(s.Routines, r)
	return r.ID, nil
}

func (s *Store) UpdateRoutine(_ context.Context, r storage.Routine) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.Routines {
		if s.Routines[i].ID == r.ID {
			s.Routines[i] = r
			return nil
		}
	}
	return sql.ErrNoRows
}

func (s *Store) DeleteRoutine(_ context.Context, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.Routines {
		if s.Routines[i].ID == id {
			s.Routines = append(s.Routines[:i], s.Routines[i+1:]...)
			return nil
		}
	}
	return nil
}

func (s *Store) SettleRoutine(_ context.Context, id int64, until time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.Routines {
		if s.Routines[i].ID == id {
			s.Routines[i].Settled = until
		}
	}
	return nil
}

func (s *Store) RecordRun(_ context.Context, run storage.RoutineRun) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	run.ID = int64(len(s.Runs) + 1)
	s.Runs = append(s.Runs, run)
	return nil
}

func (s *Store) RecentRuns(_ context.Context, limit int) ([]storage.RoutineRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := append([]storage.RoutineRun(nil), s.Runs...)
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *Store) WriteSamples(_ context.Context, samples []collector.Sample) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Samples = append(s.Samples, samples...)
	return nil
}

func (s *Store) QuerySeries(_ context.Context, series string, from, to time.Time) ([]collector.Sample, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []collector.Sample
	for _, smp := range s.Samples {
		if smp.Series == series && !smp.Time.Before(from) && !smp.Time.After(to) {
			out = append(out, smp)
		}
	}
	return out, nil
}

func (s *Store) Close() error { return nil }

// fakeRestoreLog answers the backup browser: 14 nächtliche Backups, der
// Spielerstand ändert sich alle drei Tage.
func fakeRestoreLog() string {
	var b strings.Builder
	b.WriteString("### msm-restore-job\n### dir /data/world/playerdata\n")
	now := time.Now()
	night := time.Date(now.Year(), now.Month(), now.Day(), 4, 0, 0, 0, time.Local)
	for i := range 14 {
		at := night.AddDate(0, 0, -i)
		saved := night.AddDate(0, 0, -(i/3)*3).Add(-7 * time.Hour)
		id := fmt.Sprintf("%064x", 0xab12cd00+i)
		fmt.Fprintf(&b, `{"time":%q,"id":%q,"summary":{"backup_start":%q,"backup_end":%q,"total_files_processed":7626,"total_bytes_processed":%d,"data_added_packed":%d}},`+"\n",
			at.Format(time.RFC3339), id, at.Format(time.RFC3339), at.Add(95*time.Second).Format(time.RFC3339), int64(6<<30)-int64(i)*(40<<20), int64(120+i*7)<<20)
		fmt.Fprintf(&b, `{"matches":[{"path":"/data/world/playerdata/x.dat","mtime":%q,"size":%d}],"hits":1,"snapshot":%q},`+"\n",
			saved.Format(time.RFC3339), 14200-(i/3)*900, id)
	}
	b.WriteString("### msm-job-ende\n")
	return b.String()
}

// CreateFakeWorld builds a minimal MC data dir (playerdata + usercache) for
// the restore dropdown in mock mode. Returns the data dir path.
func CreateFakeWorld(base string) (string, error) {
	dataDir := filepath.Join(base, "data")
	pd := filepath.Join(dataDir, "world", "playerdata")
	if err := os.MkdirAll(pd, 0o755); err != nil {
		return "", err
	}
	players := map[string]string{
		"069a79f4-44e9-4726-a5be-fca90e38aaf5": "Steve",
		"853c80ef-3c37-49fd-aa49-938b674adae6": "Alex",
		"deadbeef-0000-4000-8000-000000000001": "", // nicht mehr im usercache
	}
	var cache []map[string]string
	for uuid, name := range players {
		if err := os.WriteFile(filepath.Join(pd, uuid+".dat"), []byte("fake nbt"), 0o644); err != nil {
			return "", err
		}
		if name != "" {
			cache = append(cache, map[string]string{"name": name, "uuid": uuid, "expiresOn": "2026-08-01 00:00:00 +0000"})
		}
	}
	data, err := json.Marshal(cache)
	if err != nil {
		return "", err
	}
	props := "#Minecraft server properties\ndifficulty=easy\nmax-players=20\nmotd=Willkommen bei \\u00A7aMSM\nview-distance=10\nsimulation-distance=10\n"
	if err := os.WriteFile(filepath.Join(dataDir, "server.properties"), []byte(props), 0o644); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dataDir, "usercache.json"), data, 0o644); err != nil {
		return "", err
	}
	// Loader-Anzeige: MSM liest die Version aus dem Dateinamen
	if err := os.WriteFile(filepath.Join(dataDir, "fabric-server-mc.1.21.1-loader.0.19.4-launcher.2.0.1.jar"), nil, 0o644); err != nil {
		return "", err
	}
	return dataDir, nil
}

// --- Soll-Zustand (Phase 4.5) ---

func (s *Store) SetDesiredState(_ context.Context, container, state string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Desired == nil {
		s.Desired = map[string]string{}
	}
	s.Desired[container] = state
	return nil
}

func (s *Store) ListDesiredStates(_ context.Context) ([]storage.DesiredState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []storage.DesiredState
	for c, st := range s.Desired {
		out = append(out, storage.DesiredState{Container: c, State: st, Updated: time.Now()})
	}
	return out, nil
}

// --- Wartungsfenster (Phase 4.6) ---

func (s *Store) CreateWindow(_ context.Context, w storage.MaintenanceWindow) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w.ID = s.nextID
	s.nextID++
	s.Windows = append(s.Windows, w)
	return w.ID, nil
}

func (s *Store) ListWindows(_ context.Context) ([]storage.MaintenanceWindow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]storage.MaintenanceWindow(nil), s.Windows...), nil
}

func (s *Store) MarkWindow(_ context.Context, id int64, started, ended, stoppedServer bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.Windows {
		if s.Windows[i].ID == id {
			s.Windows[i].Started, s.Windows[i].Ended, s.Windows[i].StoppedServer = started, ended, stoppedServer
			return nil
		}
	}
	return sql.ErrNoRows
}

func (s *Store) EndWindowNow(_ context.Context, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.Windows {
		if s.Windows[i].ID == id && !s.Windows[i].Ended {
			s.Windows[i].End = time.Now()
			return nil
		}
	}
	return sql.ErrNoRows
}

func (s *Store) DeleteWindow(_ context.Context, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.Windows {
		if s.Windows[i].ID == id {
			s.Windows = append(s.Windows[:i], s.Windows[i+1:]...)
			return nil
		}
	}
	return nil
}

func (s *Store) MarkWindowNotified(_ context.Context, id int64, stage string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.Windows {
		if s.Windows[i].ID == id {
			switch stage {
			case "1h":
				s.Windows[i].Notified1h = true
			case "5m":
				s.Windows[i].Notified5m = true
			}
			return nil
		}
	}
	return sql.ErrNoRows
}
