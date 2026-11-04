package cmd

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thegoldenmule/tally/internal/claudeplugin"
)

// runClaudeCmd runs `tally claude <args>` with no claude CLI on PATH and an
// empty, temporary Claude config dir.
func runClaudeCmd(t *testing.T, args ...string) (string, error) {
	t.Helper()
	t.Setenv("PATH", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	var out bytes.Buffer
	rootCmd.SetOut(&out)
	rootCmd.SetErr(&out)
	t.Cleanup(func() {
		rootCmd.SetOut(nil)
		rootCmd.SetErr(nil)
		rootCmd.SetArgs(nil)
		claudeStatusJSON, claudeDataDir = false, ""
	})
	rootCmd.SetArgs(append([]string{"claude"}, args...))
	err := rootCmd.Execute()
	return out.String(), err
}

func TestClaudeStatusExitsNonZeroWhenBroken(t *testing.T) {
	out, err := runClaudeCmd(t, "status", "--json", "--data-dir", t.TempDir())
	if !errors.Is(err, errClaudeBroken) {
		t.Fatalf("err %v", err)
	}
	if !strings.Contains(out, `"health": "broken"`) {
		t.Errorf("json output %s", out)
	}
}

func TestClaudeManualCommandsPerAction(t *testing.T) {
	data := t.TempDir()
	out, err := runClaudeCmd(t, "uninstall", "--data-dir", data)
	if !errors.Is(err, claudeplugin.ErrCLINotFound) {
		t.Fatalf("err %v", err)
	}
	if !strings.Contains(out, "claude plugin uninstall tally@tally-local") || strings.Contains(out, "plugin install") {
		t.Errorf("uninstall printed %s", out)
	}
	out, _ = runClaudeCmd(t, "install", "--data-dir", data)
	if !strings.Contains(out, "claude plugin install tally@tally-local") || !strings.Contains(out, "marketplace add") {
		t.Errorf("install printed %s", out)
	}
	out, _ = runClaudeCmd(t, "repair", "--data-dir", data)
	if !strings.Contains(out, "plugin enable") {
		t.Errorf("repair printed %s", out)
	}
}

func TestClaudeDataDirIsAbsolute(t *testing.T) {
	got, err := claudeDataDirAbs(filepath.Join("rel", "data"))
	if err != nil || !filepath.IsAbs(got) {
		t.Errorf("claudeDataDirAbs = %q, %v", got, err)
	}
	t.Setenv("TALLY_DATA_DIR", "rel-env")
	if got, err := claudeDataDirAbs(""); err != nil || !filepath.IsAbs(got) {
		t.Errorf("from env = %q, %v", got, err)
	}
}
