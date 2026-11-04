package autostart

import (
	"encoding/xml"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"

	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/winreg"
)

// awkward exercises escaping: spaces (macOS data dir), XML and shell
// metacharacters, systemd specifiers.
var awkward = Spec{
	Exe:     "/Users/Jo & Co/Library/Application Support/tally/bin/tally",
	DataDir: "/Users/Jo & Co/Library/Application Support/tally 100%$x",
}

func TestDefaultEnvRefusesInTests(t *testing.T) {
	if _, err := DefaultEnv(); !errors.Is(err, ErrInTest) {
		t.Fatalf("DefaultEnv in a test: %v", err)
	}
}

func TestRenderLaunchdPlist(t *testing.T) {
	plist, err := RenderLaunchdPlist(awkward)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"<string>" + runtime.LaunchdLabel + "</string>",
		"<key>KeepAlive</key>\n\t<dict>\n\t\t<key>SuccessfulExit</key>\n\t\t<false/>\n\t</dict>",
		"<key>RunAtLoad</key>\n\t<true/>",
		"<string>/Users/Jo &amp; Co/Library/Application Support/tally/bin/tally</string>",
		"<string>daemon</string>", "<string>--data-dir</string>",
		"<key>TALLY_SUPERVISOR</key>\n\t\t<string>launchd</string>",
	} {
		if !strings.Contains(plist, want) {
			t.Errorf("plist lacks %q:\n%s", want, plist)
		}
	}
	// Well-formed XML whose decoded strings round-trip the raw paths.
	dec := xml.NewDecoder(strings.NewReader(plist))
	var texts []string
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("plist is not well-formed XML: %v", err)
		}
		if cd, ok := tok.(xml.CharData); ok && strings.TrimSpace(string(cd)) != "" {
			texts = append(texts, string(cd))
		}
	}
	if !contains(texts, awkward.Exe) || !contains(texts, awkward.DataDir) {
		t.Fatalf("paths do not round-trip: %q", texts)
	}
	if _, err := RenderLaunchdPlist(Spec{Exe: "/a/{{x}}", DataDir: "/d"}); err == nil {
		t.Fatal("template action accepted")
	}
	if _, err := RenderLaunchdPlist(Spec{Exe: "tally", DataDir: "/d"}); err == nil {
		t.Fatal("relative exe accepted")
	}
}

// TestLaunchdPlistLint validates the plist with plutil (macOS; the local
// macOS leg of CI, PLAN.md §14).
func TestLaunchdPlistLint(t *testing.T) {
	plutil, err := exec.LookPath("plutil")
	if err != nil {
		t.Skip("plutil not available (macOS only)")
	}
	plist, _ := RenderLaunchdPlist(awkward)
	path := filepath.Join(t.TempDir(), runtime.LaunchdLabel+".plist")
	if err := os.WriteFile(path, []byte(plist), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(plutil, "-lint", path).CombinedOutput(); err != nil {
		t.Fatalf("plutil -lint: %v\n%s", err, out)
	}
	// And the values launchd will read are the raw ones.
	out, err := exec.Command(plutil, "-extract", "ProgramArguments.0", "raw", "-o", "-", path).Output()
	if err != nil || strings.TrimSpace(string(out)) != awkward.Exe {
		t.Fatalf("ProgramArguments.0 = %q %v", out, err)
	}
	out, err = exec.Command(plutil, "-extract", "KeepAlive.SuccessfulExit", "raw", "-o", "-", path).Output()
	if err != nil || strings.TrimSpace(string(out)) != "false" {
		t.Fatalf("KeepAlive.SuccessfulExit = %q %v", out, err)
	}
	// stdout/stderr go nowhere launchd would grow without bound.
	for _, k := range []string{"StandardOutPath", "StandardErrorPath"} {
		out, err = exec.Command(plutil, "-extract", k, "raw", "-o", "-", path).Output()
		if err != nil || strings.TrimSpace(string(out)) != "/dev/null" {
			t.Fatalf("%s = %q %v", k, out, err)
		}
	}
}

func TestRenderSystemdUnit(t *testing.T) {
	unit, err := RenderSystemdUnit(awkward)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`ExecStart="/Users/Jo & Co/Library/Application Support/tally/bin/tally" "daemon" "--data-dir" "/Users/Jo & Co/Library/Application Support/tally 100%%$$x"`,
		"Restart=on-failure\n", "RestartSec=2\n", "SuccessExitStatus=0\n",
		"Environment=TALLY_SUPERVISOR=systemd\n", "WantedBy=default.target\n",
		"WorkingDirectory=/Users/Jo & Co/Library/Application Support/tally 100%%$x\n",
	} {
		if !strings.Contains(unit, want) {
			t.Errorf("unit lacks %q:\n%s", want, unit)
		}
	}
}

// TestSystemdUnitVerify runs systemd-analyze --user verify on the rendered
// unit when available (ubuntu CI, PLAN.md §14).
func TestSystemdUnitVerify(t *testing.T) {
	sa, err := exec.LookPath("systemd-analyze")
	if err != nil {
		t.Skip("systemd-analyze not available")
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "bin dir", "tally")
	data := filepath.Join(dir, "data dir")
	_ = os.MkdirAll(filepath.Dir(exe), 0o755)
	_ = os.MkdirAll(data, 0o700)
	if err := os.WriteFile(exe, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	unit, err := RenderSystemdUnit(Spec{Exe: exe, DataDir: data})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, runtime.ServiceName+".service")
	if err := os.WriteFile(path, []byte(unit), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(sa, "--user", "verify", path).CombinedOutput()
	s := string(out)
	if err != nil && !strings.Contains(s, runtime.ServiceName+".service") {
		// No user manager or D-Bus on this host: verify could not even load.
		t.Skipf("systemd-analyze --user verify unavailable here: %v\n%s", err, s)
	}
	for _, line := range strings.Split(s, "\n") {
		if strings.Contains(line, runtime.ServiceName+".service") {
			t.Errorf("systemd-analyze: %s", line)
		}
	}
	t.Logf("systemd-analyze --user verify: ok (%q)", strings.TrimSpace(s))
}

func TestRenderDesktopEntry(t *testing.T) {
	entry, err := RenderDesktopEntry(Spec{Exe: `/opt/t"ally/bin/tally`, DataDir: "/home/me/.local/share/tally 5%"})
	if err != nil {
		t.Fatal(err)
	}
	want := `Exec="/opt/t\\"ally/bin/tally" "daemon" "--data-dir" "/home/me/.local/share/tally 5%%"`
	if !strings.Contains(entry, want) || !strings.Contains(entry, "Type=Application") {
		t.Fatalf("entry:\n%s\nwant %s", entry, want)
	}
	if dfv, err := exec.LookPath("desktop-file-validate"); err == nil {
		path := filepath.Join(t.TempDir(), "tally.desktop")
		_ = os.WriteFile(path, []byte(entry), 0o644)
		if out, err := exec.Command(dfv, path).CombinedOutput(); err != nil {
			t.Fatalf("desktop-file-validate: %v\n%s", err, out)
		}
	}
}

func TestRunKeyValue(t *testing.T) {
	got := RunKeyValue(Spec{Exe: `C:\Users\Jo Co\AppData\Local\tally\bin\tally.exe`, DataDir: `C:\Users\Jo Co\AppData\Local\tally`})
	want := `"C:\Users\Jo Co\AppData\Local\tally\bin\tally.exe" start --data-dir "C:\Users\Jo Co\AppData\Local\tally"`
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	for in, want := range map[string]string{`plain`: `plain`, ``: `""`, `a b\`: `"a b\\"`, `a"b`: `"a\"b"`, `C:\x\"y`: `"C:\x\\\"y"`} {
		if got := windowsQuote(in); got != want {
			t.Errorf("windowsQuote(%q) = %s, want %s", in, got, want)
		}
	}
}

func fakeEnv(t *testing.T, goos string, systemd bool) (Env, *winreg.Memory) {
	t.Helper()
	home := t.TempDir()
	reg := winreg.NewMemory()
	return Env{
		GOOS: goos, Home: home, ConfigHome: filepath.Join(home, ".config"),
		SystemdUser: func() bool { return systemd },
		Registry:    reg.Open,
		Output:      func(string, ...string) (string, error) { return "", errors.New("no commands in tests") },
	}, reg
}

func TestForPicksTheMechanism(t *testing.T) {
	cases := []struct {
		goos    string
		systemd bool
		want    Kind
	}{
		{"darwin", false, KindLaunchd},
		{"linux", true, KindSystemd},
		{"linux", false, KindXDG},
		{"windows", false, KindRunKey},
	}
	for _, c := range cases {
		env, _ := fakeEnv(t, c.goos, c.systemd)
		m, err := For(env)
		if err != nil || m.Kind() != c.want {
			t.Errorf("%s systemd=%v: %v %v", c.goos, c.systemd, m, err)
		}
	}
	if _, err := For(Env{GOOS: "plan9"}); err == nil {
		t.Fatal("plan9 supported?")
	}
	env, _ := fakeEnv(t, "linux", false)
	if len(All(env)) != 2 {
		t.Fatal("linux uninstall must check systemd and xdg")
	}
	// An existing unit wins even when the user manager is unreachable now.
	// (The systemd manager is only linked into darwin and linux builds.)
	if goruntime.GOOS == "windows" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(runtime.SystemdUserUnitPath(env.Home)), 0o700)
	_ = os.WriteFile(runtime.SystemdUserUnitPath(env.Home), []byte("[Unit]\n"), 0o600)
	if m, _ := For(env); m.Kind() != KindSystemd {
		t.Fatalf("existing unit ignored: %s", m.Kind())
	}
}

func TestRunKeyRoundTrip(t *testing.T) {
	env, reg := fakeEnv(t, "windows", false)
	m := newRunKey(env)
	spec := Spec{Exe: `C:\t\bin\tally.exe`, DataDir: `C:\t`}
	if goruntime.GOOS != "windows" {
		spec = Spec{Exe: "/t/bin/tally", DataDir: "/t"}
	}
	if ok, _ := m.Installed(); ok {
		t.Fatal("installed before install")
	}
	if _, err := m.Install(spec); err != nil {
		t.Fatal(err)
	}
	k, _ := reg.Open(winreg.RunKeyPath)
	v, expand, err := k.GetString("tally")
	if err != nil || expand || v != RunKeyValue(spec) {
		t.Fatalf("run value %q %v %v", v, expand, err)
	}
	if ok, _ := m.Installed(); !ok || m.Supervised() || !errors.Is(m.Start(), ErrNotSupervised) {
		t.Fatal("run key state")
	}
	if err := m.Uninstall(); err != nil {
		t.Fatal(err)
	}
	if err := m.Uninstall(); err != nil {
		t.Fatal("second uninstall:", err)
	}
	if len(reg.Values(winreg.RunKeyPath)) != 0 {
		t.Fatalf("left %v", reg.Values(winreg.RunKeyPath))
	}
}

func TestXDGRoundTrip(t *testing.T) {
	env, _ := fakeEnv(t, "linux", false)
	m := newXDG(env)
	notes, err := m.Install(Spec{Exe: "/t/bin/tally", DataDir: "/t"})
	if err != nil || len(notes) == 0 {
		t.Fatal(notes, err)
	}
	if !strings.HasPrefix(m.Location(), env.ConfigHome) {
		t.Fatalf("location %s outside the temp config home", m.Location())
	}
	if ok, _ := m.Installed(); !ok {
		t.Fatal("not installed")
	}
	if err := m.Uninstall(); err != nil {
		t.Fatal(err)
	}
	if ok, _ := m.Installed(); ok {
		t.Fatal("still installed")
	}
}

// TestRealManagersRefuseInTests: the kardianos-backed managers never act
// inside `go test`, whatever Env they are given.
func TestRealManagersRefuseInTests(t *testing.T) {
	for _, goos := range []string{"darwin", "linux"} {
		if goruntime.GOOS != goos {
			continue
		}
		env, _ := fakeEnv(t, goos, true)
		var m Manager = newLaunchd(env)
		if goos == "linux" {
			m = newSystemd(env)
		}
		if _, err := m.Install(Spec{Exe: "/t/bin/tally", DataDir: "/t"}); err == nil {
			t.Fatal("real manager installed inside a test")
		}
		if err := m.Start(); err == nil {
			t.Fatal("real manager started inside a test")
		}
		if ok, _ := m.Installed(); ok {
			t.Fatal("temp home has a registration")
		}
	}
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}
