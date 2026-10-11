package install

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// unitFile holds the keys of a unit file, by section and then by key. A key
// can occur more than one time, so each key holds a list of values.
type unitFile map[string]map[string][]string

// parseUnit reads the systemd unit format: [Section] lines, Key=Value lines,
// and comment lines that start with # or ;.
func parseUnit(t *testing.T, text string) unitFile {
	t.Helper()
	u := unitFile{}
	section := ""
	sc := bufio.NewScanner(strings.NewReader(text))
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		switch {
		case line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";"):
		case strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]"):
			section = line[1 : len(line)-1]
			if _, ok := u[section]; ok {
				t.Errorf("line %d: section [%s] occurs two times", n, section)
			}
			u[section] = map[string][]string{}
		default:
			key, value, ok := strings.Cut(line, "=")
			if !ok || section == "" {
				t.Fatalf("line %d: %q is not a Key=Value line in a section", n, line)
			}
			if strings.HasSuffix(line, "\\") {
				t.Fatalf("line %d: a continued line is not expected", n)
			}
			key = strings.TrimSpace(key)
			u[section][key] = append(u[section][key], strings.TrimSpace(value))
		}
	}
	return u
}

// one returns the one value of a key, and fails when the key has no value or
// more than one value.
func (u unitFile) one(t *testing.T, section, key string) string {
	t.Helper()
	v := u[section][key]
	if len(v) != 1 {
		t.Fatalf("[%s] %s has %d values, want 1: %q", section, key, len(v), v)
		return ""
	}
	return v[0]
}

// TestUnitFile checks the systemd user unit of spec leaf user-unit: it starts
// codeview at login and starts it again after a crash (D009, D032 to D036).
func TestUnitFile(t *testing.T) {
	// The embedded text is the file that the owner copies.
	onDisk, err := os.ReadFile(UnitName)
	if err != nil {
		t.Fatal(err)
	}
	if string(onDisk) != Unit {
		t.Fatal("the embedded unit differs from codeview.service")
	}
	u := parseUnit(t, Unit)

	for _, s := range []string{"Unit", "Service", "Install"} {
		if _, ok := u[s]; !ok {
			t.Errorf("section [%s] is missing", s)
		}
	}
	if u.one(t, "Unit", "Description") == "" {
		t.Error("[Unit] Description is empty")
	}

	// D035, at login: the user manager starts default.target when you log in.
	if got := u["Install"]["WantedBy"]; len(got) != 1 || got[0] != "default.target" {
		t.Errorf("[Install] WantedBy = %q, want default.target", got)
	}

	// D032: the unit starts the binary below ~/.local/bin, with no flags. The
	// roots and the listen address stay in the config file (D013).
	if got := u.one(t, "Service", "ExecStart"); got != "%h/.local/bin/codeview" {
		t.Errorf("[Service] ExecStart = %q, want %%h/.local/bin/codeview", got)
	}
	// D033: Type=exec fails the start when the binary is missing.
	if got := u.one(t, "Service", "Type"); got != "exec" {
		t.Errorf("[Service] Type = %q, want exec", got)
	}

	// After a crash: on-failure restarts on a non-zero exit, a signal or a
	// core dump. A stop by systemctl ends with SIGTERM and exit 0, so it does
	// not restart.
	if got := u.one(t, "Service", "Restart"); got != "on-failure" {
		t.Errorf("[Service] Restart = %q, want on-failure", got)
	}
	delay, err := time.ParseDuration(u.one(t, "Service", "RestartSec"))
	if err != nil || delay < time.Second {
		t.Errorf("[Service] RestartSec = %q, want 1s or more", u["Service"]["RestartSec"])
	}
	// D034: after a number of failed starts, systemd stops trying. The number
	// of restarts in the interval must be smaller than the burst, or a crash
	// loop never stops.
	interval, err := time.ParseDuration(u.one(t, "Unit", "StartLimitIntervalSec") + "s")
	if err != nil {
		t.Fatalf("[Unit] StartLimitIntervalSec: %v", err)
	}
	burst := u.one(t, "Unit", "StartLimitBurst")
	if burst != "5" {
		t.Errorf("[Unit] StartLimitBurst = %q, want 5", burst)
	}
	if starts := int(interval/delay) + 1; starts < 5 {
		t.Errorf("only %d starts fit in %s with RestartSec %s, so the start limit of 5 never stops a crash loop", starts, interval, delay)
	}

	// D036 and own-roots: the unit names no directory, no environment and no
	// sandbox option that needs a mount namespace.
	for _, key := range []string{"Environment", "EnvironmentFile", "WorkingDirectory", "ProtectHome", "ProtectSystem", "ReadOnlyPaths", "PrivateUsers"} {
		if v, ok := u["Service"][key]; ok {
			t.Errorf("[Service] %s = %q, want no such key", key, v)
		}
	}
	if strings.Contains(Unit, "/code/") || strings.Contains(Unit, "/work") {
		t.Error("the unit names a code or work directory. Roots belong in the config file (D013)")
	}
}

// TestReadmeInstallMatchesUnit checks that the install steps in the README
// use the paths of the unit, so the two cannot drift apart.
func TestReadmeInstallMatchesUnit(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	readme := string(data)
	for _, want := range []string{
		"go build -o ~/.local/bin/codeview ./cmd/codeview",
		"internal/install/" + UnitName,
		"~/.config/systemd/user/" + UnitName,
		"systemctl --user enable --now " + UnitName,
	} {
		if !strings.Contains(readme, want) {
			t.Errorf("the README does not contain %q", want)
		}
	}
}
