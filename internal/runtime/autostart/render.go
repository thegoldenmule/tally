package autostart

import (
	"errors"
	"path/filepath"
	"strings"

	"tally/internal/runtime"
)

// errTemplateAction: kardianos parses the rendered file as a template, so it
// must not contain "{{".
var errTemplateAction = errors.New(`autostart: paths must not contain "{{"`)

var xmlEscaper = strings.NewReplacer(`&`, "&amp;", `<`, "&lt;", `>`, "&gt;", `"`, "&quot;", `'`, "&apos;")

// LaunchdLogPath is where launchd sends the daemon's stdout and stderr (the
// structured log is logs/daemon.log; this only catches panics and the
// startup line).
func LaunchdLogPath(dataDir string) string { return filepath.Join(dataDir, "logs", "launchd.log") }

// RenderLaunchdPlist renders the user agent plist (PLAN.md §10.3).
func RenderLaunchdPlist(spec Spec) (string, error) {
	if err := spec.validate(); err != nil {
		return "", err
	}
	x := xmlEscaper.Replace
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + x(runtime.LaunchdLabel) + `</string>
	<key>ProgramArguments</key>
	<array>
		<string>` + x(spec.Exe) + `</string>
`)
	for _, a := range spec.Args() {
		b.WriteString("\t\t<string>" + x(a) + "</string>\n")
	}
	b.WriteString(`	</array>
	<key>WorkingDirectory</key>
	<string>` + x(spec.DataDir) + `</string>
	<key>EnvironmentVariables</key>
	<dict>
		<key>` + EnvSupervisor + `</key>
		<string>launchd</string>
	</dict>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<dict>
		<key>SuccessfulExit</key>
		<false/>
	</dict>
	<key>ThrottleInterval</key>
	<integer>10</integer>
	<key>StandardOutPath</key>
	<string>` + x(LaunchdLogPath(spec.DataDir)) + `</string>
	<key>StandardErrorPath</key>
	<string>` + x(LaunchdLogPath(spec.DataDir)) + `</string>
</dict>
</plist>
`)
	return noActions(b.String())
}

// systemdQuote quotes one ExecStart word: double quotes with C-style
// escapes, "%" as "%%" (specifiers) and "$" as "$$" (variable expansion).
func systemdQuote(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%", "$", "$$", "\n", `\n`)
	return `"` + r.Replace(s) + `"`
}

// RenderSystemdUnit renders the systemd user unit (PLAN.md §10.3). Exit 0
// means "do not restart" (lock held elsewhere, clean stop); any other exit,
// including 75 after an update, and crashes are restarted after 2 s.
func RenderSystemdUnit(spec Spec) (string, error) {
	if err := spec.validate(); err != nil {
		return "", err
	}
	words := []string{systemdQuote(spec.Exe)}
	for _, a := range spec.Args() {
		words = append(words, systemdQuote(a))
	}
	pathOnly := strings.NewReplacer("%", "%%", "\n", "")
	unit := `[Unit]
Description=tally local time tracker daemon
Documentation=https://github.com/thegoldenmule/tally

[Service]
Type=simple
ExecStart=` + strings.Join(words, " ") + `
WorkingDirectory=` + pathOnly.Replace(spec.DataDir) + `
Environment=` + EnvSupervisor + `=systemd
Restart=on-failure
RestartSec=2
SuccessExitStatus=0

[Install]
WantedBy=default.target
`
	return noActions(unit)
}

// desktopQuote quotes one Exec word per the Desktop Entry spec: reserved
// characters inside double quotes are backslash-escaped, then the string
// value's own backslashes are escaped, and "%" becomes "%%".
func desktopQuote(s string) string {
	inner := strings.NewReplacer(`"`, `\"`, "`", "\\`", "$", `\$`, `\`, `\\`).Replace(s)
	inner = strings.ReplaceAll(inner, `\`, `\\`)
	return `"` + strings.ReplaceAll(inner, "%", "%%") + `"`
}

// RenderDesktopEntry renders ~/.config/autostart/tally.desktop for Linux
// desktops without a systemd user manager.
func RenderDesktopEntry(spec Spec) (string, error) {
	if err := spec.validate(); err != nil {
		return "", err
	}
	words := []string{desktopQuote(spec.Exe)}
	for _, a := range spec.Args() {
		words = append(words, desktopQuote(a))
	}
	return `[Desktop Entry]
Type=Application
Name=tally
Comment=Local time tracker daemon
Exec=` + strings.Join(words, " ") + `
Terminal=false
NoDisplay=true
X-GNOME-Autostart-enabled=true
`, nil
}

// windowsQuote quotes one command-line argument for CommandLineToArgvW.
func windowsQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\"") {
		return s
	}
	var b strings.Builder
	b.WriteByte('"')
	slashes := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '\\':
			slashes++
		case '"':
			b.WriteString(strings.Repeat(`\`, 2*slashes+1))
			slashes = 0
		default:
			b.WriteString(strings.Repeat(`\`, slashes))
			slashes = 0
		}
		if c != '\\' {
			b.WriteByte(c)
		}
	}
	b.WriteString(strings.Repeat(`\`, 2*slashes))
	b.WriteByte('"')
	return b.String()
}

// RunKeyValue is the Run value's command line. It runs `tally start`, which
// spawns the daemon detached without a console window and exits, rather
// than `tally daemon`, which would keep a console window open for the whole
// session.
func RunKeyValue(spec Spec) string {
	return windowsQuote(spec.Exe) + " start --data-dir " + windowsQuote(spec.DataDir)
}

func noActions(s string) (string, error) {
	if strings.Contains(s, "{{") {
		return "", errTemplateAction
	}
	return s, nil
}
