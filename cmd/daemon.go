package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"tally/internal/web"
)

// defaultPort is the preferred daemon port (plan 10.2).
const defaultPort = 47615

var (
	daemonPort    int
	daemonDev     bool
	daemonDataDir string
)

// daemonCmd runs the long-lived daemon in the foreground.
var daemonCmd = &cobra.Command{
	Use:   "daemon",
	Short: "Run the tally daemon in the foreground",
	Long: "Run the tally daemon in the foreground. Phase 0 only serves the embedded UI on 127.0.0.1;\n" +
		"locking, auth and the API arrive with the daemon runtime work package.",
	RunE: func(cmd *cobra.Command, args []string) error {
		port := daemonPort
		if !cmd.Flags().Changed("port") {
			if env := os.Getenv("TALLY_PORT"); env != "" {
				p, err := strconv.Atoi(env)
				if err != nil {
					return fmt.Errorf("invalid TALLY_PORT %q: %w", env, err)
				}
				port = p
			}
		}
		ln, err := listenLoopback(port)
		if err != nil {
			return err
		}
		return serve(cmd.Context(), ln, cmd.OutOrStdout())
	},
}

// listenLoopback binds 127.0.0.1:port, falling back to an ephemeral port when
// the preferred one is taken.
func listenLoopback(port int) (net.Listener, error) {
	ln, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err == nil {
		return ln, nil
	}
	return net.Listen("tcp4", "127.0.0.1:0")
}

// serve serves the embedded UI on ln until the context is cancelled or the
// process receives SIGINT/SIGTERM.
func serve(parent context.Context, ln net.Listener, out io.Writer) error {
	if parent == nil {
		parent = context.Background()
	}
	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := &http.Server{Handler: web.Handler(), ReadHeaderTimeout: 10 * time.Second}
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()
	fmt.Fprintf(out, "tally listening on http://%s\n", ln.Addr())

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func init() {
	rootCmd.AddCommand(daemonCmd)
	daemonCmd.Flags().IntVar(&daemonPort, "port", defaultPort, "preferred port on 127.0.0.1 (env TALLY_PORT); falls back to a random port if busy")
	daemonCmd.Flags().BoolVar(&daemonDev, "dev", false, "development mode (reserved; implemented by the daemon runtime)")
	daemonCmd.Flags().StringVar(&daemonDataDir, "data-dir", "", "data directory (reserved; implemented by the daemon runtime)")
}
