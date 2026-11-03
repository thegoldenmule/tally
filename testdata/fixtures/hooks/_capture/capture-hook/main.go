// capture-hook is the C0 payload-discovery hook. It is registered for every
// Claude Code hook event and appends one JSON line per invocation to a log
// file: a high-resolution timestamp, argv, pid/ppid, cwd, the CLAUDE*/selected
// environment variables, and the raw stdin (verbatim, plus parsed if it is JSON).
//
// It never writes to stdout or stderr and always exits 0.
//
// Usage (exec form): capture-hook --log <file> [--sleep <ms>] [--tag <label>] [anything...]
// --sleep delays the write (used to test whether async/sync is honoured).
// If --log is absent, CAPTURE_LOG is used, else ./capture.jsonl.
//
// Build: go build -o capture-hook ./main.go   (stdlib only; no module needed)
package main

import (
	"encoding/json"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

type record struct {
	TS         string            `json:"ts"`
	TSUnixNano int64             `json:"ts_unix_nano"`
	TSWritten  string            `json:"ts_written,omitempty"`
	Argv       []string          `json:"argv"`
	Pid        int               `json:"pid"`
	Ppid       int               `json:"ppid"`
	ProcCwd    string            `json:"proc_cwd"`
	Env        map[string]string `json:"env"`
	EnvKeysAll []string          `json:"env_keys_all"`
	StdinBytes int               `json:"stdin_bytes"`
	StdinRaw   string            `json:"stdin_raw"`
	Stdin      json.RawMessage   `json:"stdin,omitempty"`
	Err        string            `json:"err,omitempty"`
}

func main() {
	defer func() { _ = recover(); os.Exit(0) }()

	now := time.Now()
	logPath := os.Getenv("CAPTURE_LOG")
	sleepMS := 0
	for i := 1; i < len(os.Args)-1; i++ {
		switch os.Args[i] {
		case "--log":
			logPath = os.Args[i+1]
		case "--sleep":
			sleepMS, _ = strconv.Atoi(os.Args[i+1])
		}
	}
	if logPath == "" {
		logPath = "capture.jsonl"
	}

	r := record{
		TS:         now.UTC().Format(time.RFC3339Nano),
		TSUnixNano: now.UnixNano(),
		Argv:       os.Args,
		Pid:        os.Getpid(),
		Ppid:       os.Getppid(),
		Env:        map[string]string{},
	}
	r.ProcCwd, _ = os.Getwd()

	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		r.EnvKeysAll = append(r.EnvKeysAll, k)
		if strings.HasPrefix(k, "CLAUDE") || strings.HasPrefix(k, "ANTHROPIC_BASE") || strings.HasPrefix(k, "CAPTURE_") ||
			k == "PWD" || k == "AI_AGENT" || k == "SHELL" || k == "TERM" || k == "TERM_PROGRAM" || k == "TALLY_CHILD" {
			r.Env[k] = v
		}
	}
	sort.Strings(r.EnvKeysAll)

	b, err := io.ReadAll(io.LimitReader(os.Stdin, 64<<20))
	if err != nil {
		r.Err = err.Error()
	}
	r.StdinBytes = len(b)
	r.StdinRaw = string(b)
	if json.Valid(b) {
		r.Stdin = json.RawMessage(b)
	}

	if sleepMS > 0 {
		time.Sleep(time.Duration(sleepMS) * time.Millisecond)
		r.TSWritten = time.Now().UTC().Format(time.RFC3339Nano)
	}

	line, err := json.Marshal(r)
	if err != nil {
		return
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, _ = f.Write(append(line, '\n'))
	_ = f.Close()
}
