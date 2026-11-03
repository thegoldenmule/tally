// Package client is how CLI commands talk to a running daemon (PLAN.md
// §10.2): it reads daemon.json for the port and auth.token for the secret,
// and calls the daemon on 127.0.0.1 with `Authorization: Bearer <token>`.
// Requests never go through a proxy.
package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	goruntime "runtime"
	"strconv"
	"time"

	"tally/internal/runtime"
)

// Endpoint paths (mirrors internal/api/server; kept here so the CLI does not
// import the server).
const (
	pathAuthCode   = "/auth/code"
	pathSignOutAll = "/auth/sign-out-all"
	pathHealth     = "/control/health"
	pathStop       = "/control/stop"
)

// Client talks to one running daemon.
type Client struct {
	Info  runtime.DaemonInfo
	token string
	http  *http.Client
}

// Connect returns a client for the daemon of p. It fails with
// runtime.ErrNoDaemon if none is running and runtime.ErrNoToken if the data
// directory has no auth.token.
func Connect(p runtime.Paths) (*Client, error) {
	info, err := runtime.ReadDaemonInfo(p)
	if err != nil {
		return nil, err
	}
	tok, err := runtime.ReadToken(p)
	if err != nil {
		return nil, err
	}
	return &Client{Info: info, token: tok, http: &http.Client{
		Timeout:   10 * time.Second,
		Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true},
		// Never follow redirects with the bearer token attached.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// BaseURL is the daemon's canonical origin, http://127.0.0.1:<port>.
func (c *Client) BaseURL() string { return "http://127.0.0.1:" + strconv.Itoa(c.Info.Port) }

// Do sends an authenticated request and decodes a JSON response into out
// (when non-nil). A non-2xx status is an error carrying the body's detail.
func (c *Client) Do(ctx context.Context, method, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL()+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		var p struct{ Detail string }
		_ = json.Unmarshal(body, &p)
		if p.Detail == "" {
			p.Detail = http.StatusText(resp.StatusCode)
		}
		return fmt.Errorf("daemon: %s %s: %d %s", method, path, resp.StatusCode, p.Detail)
	}
	if out != nil {
		return json.Unmarshal(body, out)
	}
	return nil
}

// Health is GET /control/health.
type Health struct {
	PID     int    `json:"pid"`
	Version string `json:"version"`
	Port    int    `json:"port"`
}

// Health checks that the daemon answers and that it is the one daemon.json names.
func (c *Client) Health(ctx context.Context) (Health, error) {
	var h Health
	if err := c.Do(ctx, http.MethodGet, pathHealth, &h); err != nil {
		return h, err
	}
	if h.PID != c.Info.PID {
		return h, fmt.Errorf("daemon: port %d answers with pid %d, daemon.json says %d", c.Info.Port, h.PID, c.Info.PID)
	}
	return h, nil
}

// SignOutAll rotates the daemon's session key, signing every browser out.
func (c *Client) SignOutAll(ctx context.Context) error {
	return c.Do(ctx, http.MethodPost, pathSignOutAll, nil)
}

// Stop asks the daemon to shut down (it exits 0).
func (c *Client) Stop(ctx context.Context) error { return c.Do(ctx, http.MethodPost, pathStop, nil) }

// Code is a one-time browser sign-in code.
type Code struct {
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expires_at"`
	// Path is "/auth?code=…".
	Path string `json:"path"`
}

// AuthCode gets a one-time code for `tally open`.
func (c *Client) AuthCode(ctx context.Context) (Code, error) {
	var code Code
	err := c.Do(ctx, http.MethodPost, pathAuthCode, &code)
	return code, err
}

// WaitReady polls until a daemon for p is running and healthy, or timeout.
func WaitReady(ctx context.Context, p runtime.Paths, timeout time.Duration) (*Client, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var last error
	for {
		c, err := Connect(p)
		if err == nil {
			hctx, hcancel := context.WithTimeout(ctx, 2*time.Second)
			_, err = c.Health(hctx)
			hcancel()
			if err == nil {
				return c, nil
			}
		}
		last = err
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("daemon did not become ready within %s: %w", timeout, last)
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// WaitExit polls until pid is gone, or timeout.
func WaitExit(ctx context.Context, pid int, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for runtime.ProcessAlive(pid) {
		select {
		case <-ctx.Done():
			return fmt.Errorf("daemon pid %d still running after %s", pid, timeout)
		case <-time.After(100 * time.Millisecond):
		}
	}
	return nil
}

// ErrNoBrowser means no browser opener exists on this system.
var ErrNoBrowser = errors.New("client: no way to open a browser here")

// OpenBrowser opens url in the user's default browser without waiting.
func OpenBrowser(url string) error {
	var cmd *exec.Cmd
	switch goruntime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		if _, err := exec.LookPath("xdg-open"); err != nil {
			return ErrNoBrowser
		}
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
