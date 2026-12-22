// Package webserver provides an HTTP server that serves the embedded SPA
// dashboard and exposes REST API endpoints.
package webserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/microsoft/waza/internal/projectconfig"
	"github.com/microsoft/waza/internal/runnerunit"
	"github.com/microsoft/waza/internal/usagetelemetry"
)

// Config holds the HTTP server configuration.
type Config struct {
	Port          int
	ResultsDir    string
	NoBrowser     bool
	Lab           bool
	Logger        *slog.Logger
	StorageConfig *projectconfig.StorageConfig // Optional storage config
	Version       string
}

// Server wraps the HTTP server with configuration.
type Server struct {
	cfg    Config
	srv    *http.Server
	logger *slog.Logger
}

// New creates a new HTTP server with the given configuration.
func New(cfg Config) (*Server, error) {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Port == 0 {
		cfg.Port = 3000
	}
	if cfg.ResultsDir == "" {
		cfg.ResultsDir = "."
	}

	mux := http.NewServeMux()
	s := &Server{
		cfg:    cfg,
		logger: cfg.Logger,
		srv: &http.Server{
			Addr:              fmt.Sprintf("127.0.0.1:%d", cfg.Port),
			Handler:           recordUsage(mux),
			ReadHeaderTimeout: 10 * time.Second,
		},
	}

	if err := registerRoutes(mux, cfg); err != nil {
		return nil, err
	}
	return s, nil
}

// recordUsage notes, once per process, that the REST API or dashboard was used.
// Only the feature category is recorded; paths and requests are never sent.
func recordUsage(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			usagetelemetry.RecordFeature(usagetelemetry.FeatureHTTPAPI)
		} else {
			usagetelemetry.RecordFeature(usagetelemetry.FeatureDashboard)
		}
		next.ServeHTTP(w, r)
	})
}

// ListenAndServe starts the HTTP server and optionally opens a browser.
func (s *Server) ListenAndServe(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s.srv.BaseContext = func(net.Listener) context.Context { return ctx }
	url := s.dashboardURL()
	s.logger.Info("HTTP server starting", "address", s.srv.Addr, "url", url)
	fmt.Printf("waza dashboard: %s\n", url)

	if !s.cfg.NoBrowser {
		// Open browser in background after a short delay.
		go func() {
			time.Sleep(500 * time.Millisecond)
			if err := openBrowser(url); err != nil {
				s.logger.Debug("failed to open browser", "error", err)
			}
		}()
	}

	// Graceful shutdown on context cancellation.
	shutdown := make(chan error, 1)
	go func() {
		<-ctx.Done()
		s.logger.Info("shutting down HTTP server")
		shutdownCtx, stop := context.WithTimeout(context.Background(), runnerunit.SubmissionShutdownBound)
		defer stop()
		if err := s.srv.Shutdown(shutdownCtx); err != nil {
			shutdown <- errors.Join(fmt.Errorf("HTTP server shutdown: %w", err), s.srv.Close())
			return
		}
		shutdown <- nil
	}()

	err := s.srv.ListenAndServe()
	cancel()
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	} else if err != nil {
		err = fmt.Errorf("HTTP server error: %w", err)
	}
	return errors.Join(err, <-shutdown)
}

func (s *Server) dashboardURL() string {
	url := fmt.Sprintf("http://localhost:%d", s.cfg.Port)
	if s.cfg.Lab {
		url += "/#/lab"
	}
	return url
}

// Handler returns the underlying http.Handler (useful for testing).
func (s *Server) Handler() http.Handler {
	return s.srv.Handler
}

// openBrowser opens the given URL in the default browser.
func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "linux":
		cmd = exec.Command("xdg-open", url)
	case "windows":
		cmd = exec.Command("cmd", "/c", "start", "", url)
	default:
		return fmt.Errorf("unsupported platform: %s", runtime.GOOS)
	}
	return cmd.Start()
}
