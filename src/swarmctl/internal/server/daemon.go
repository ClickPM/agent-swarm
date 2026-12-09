package server

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"agent-swarm/swarmctl/internal/envdetect"
	"agent-swarm/swarmctl/internal/store"
)

// HealthyDaemon checks whether server.json points at a live healthy daemon.
func HealthyDaemon(runDir string) (*store.ServerInfo, bool) {
	si, err := store.LoadServerInfo(runDir)
	if err != nil || si.Port == 0 || si.Token == "" {
		return nil, false
	}
	client := &http.Client{Timeout: 1500 * time.Millisecond}
	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/api/health", si.Port), nil)
	if err != nil {
		return si, false
	}
	req.Header.Set("X-Swarm-Token", si.Token)
	resp, err := client.Do(req)
	if err != nil {
		return si, false
	}
	defer resp.Body.Close()
	return si, resp.StatusCode == 200
}

type DaemonOpts struct {
	RunDir        string
	RunID         string
	Port          int
	IdleTimeout   time.Duration
	NoT3Push      bool
	Runtime       string
	CoordThreadID string
	OnReady       func(*store.ServerInfo)
}

func checkDaemonCompat(si *store.ServerInfo, opts DaemonOpts) error {
	if si == nil {
		return errors.New("daemon server info unavailable")
	}
	if opts.Port != 0 && si.Port != opts.Port {
		return fmt.Errorf("existing daemon listens on port %d, incompatible with requested port %d", si.Port, opts.Port)
	}
	if opts.Runtime != "" && si.Runtime != "" && si.Runtime != opts.Runtime {
		return fmt.Errorf("existing daemon runtime %q is incompatible with requested runtime %q", si.Runtime, opts.Runtime)
	}
	coordThread := opts.CoordThreadID
	if opts.Runtime == "t3" {
		coordThread = envdetect.ResolveCoordThreadID(opts.CoordThreadID)
	}
	if opts.CoordThreadID != "" && si.CoordThreadID != opts.CoordThreadID {
		return fmt.Errorf("existing daemon coord_thread_id %q is incompatible with requested %q", si.CoordThreadID, opts.CoordThreadID)
	}
	if opts.Runtime == "t3" && coordThread != si.CoordThreadID {
		return fmt.Errorf("existing daemon coord_thread_id %q is incompatible with requested %q", si.CoordThreadID, coordThread)
	}
	if opts.IdleTimeout > 0 {
		wantSec := idleTimeoutSec(opts.IdleTimeout)
		if si.IdleTimeoutSec != wantSec {
			return fmt.Errorf("existing daemon idle_timeout %ds is incompatible with requested %ds", si.IdleTimeoutSec, wantSec)
		}
	}
	wantT3Push := opts.Runtime == "t3" && !opts.NoT3Push && envdetect.CanT3PushForThread(coordThread)
	if opts.NoT3Push && si.T3PushEnabled {
		return errors.New("existing daemon has t3 push enabled, incompatible with --no-t3-push")
	}
	if wantT3Push && !si.T3PushEnabled {
		return errors.New("existing daemon has t3 push disabled, incompatible with current environment")
	}
	return nil
}

// EnsureDaemon returns an existing healthy compatible daemon or spawns a
// detached one under a per-run startup lock.
func EnsureDaemon(opts DaemonOpts) (*store.ServerInfo, error) {
	runID := opts.RunID
	if runID == "" {
		if plan, err := store.LoadPlan(opts.RunDir); err == nil {
			runID = plan.RunID
		}
	}
	if runID == "" {
		return nil, errors.New("cannot ensure daemon without a run id")
	}
	opts.RunID = runID
	idleTimeout := opts.IdleTimeout
	if idleTimeout <= 0 {
		idleTimeout = 2 * time.Hour
	}
	opts.IdleTimeout = idleTimeout

	if si, ok := HealthyDaemon(opts.RunDir); ok {
		if err := checkDaemonCompat(si, opts); err != nil {
			return nil, err
		}
		return si, nil
	}

	var out *store.ServerInfo
	err := store.WithNamedLock(opts.RunDir, "daemon-start.lock", func() error {
		if si, ok := HealthyDaemon(opts.RunDir); ok {
			if err := checkDaemonCompat(si, opts); err != nil {
				return err
			}
			out = si
			return nil
		}

		srvLock, lockErr := store.TryLockFile(filepath.Join(opts.RunDir, "server.lock"))
		if errors.Is(lockErr, store.ErrLocked) {
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				if si, ok := HealthyDaemon(opts.RunDir); ok {
					if err := checkDaemonCompat(si, opts); err != nil {
						return err
					}
					out = si
					return nil
				}
				time.Sleep(100 * time.Millisecond)
			}
			return errors.New("another daemon holds server.lock and did not become healthy within 3s")
		}
		if lockErr != nil {
			return lockErr
		}
		store.RemoveServerInfo(opts.RunDir)
		store.UnlockAndClose(srvLock)

		self, err := os.Executable()
		if err != nil {
			return err
		}
		logPath := filepath.Join(opts.RunDir, "server.log")
		logf, err := detachLogFile(logPath)
		if err != nil {
			return err
		}
		defer logf.Close()

		args := []string{"serve", "--run", runID, "--foreground",
			"--port", fmt.Sprintf("%d", opts.Port),
			"--idle-timeout", idleTimeout.String(),
			"--runtime", opts.Runtime}
		if opts.CoordThreadID != "" {
			args = append(args, "--coord-thread-id", opts.CoordThreadID)
		}
		if opts.NoT3Push {
			args = append(args, "--no-t3-push")
		}
		cmd := exec.Command(self, args...)
		cmd.Stdout = logf
		cmd.Stderr = logf
		cmd.Stdin = nil
		cmd.Env = os.Environ()
		configureDetach(cmd)
		if err := cmd.Start(); err != nil {
			return err
		}
		go func() { _ = cmd.Wait() }()

		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if si, ok := HealthyDaemon(opts.RunDir); ok {
				if err := checkDaemonCompat(si, opts); err != nil {
					return err
				}
				out = si
				return nil
			}
			time.Sleep(100 * time.Millisecond)
		}
		return errors.New("detached server did not come up within 5s (see server.log)")
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// RunForeground runs the server in the foreground until signal/shutdown.
func RunForeground(opts DaemonOpts) (*store.ServerInfo, error) {
	coordThread := opts.CoordThreadID
	if opts.Runtime == "t3" {
		coordThread = envdetect.ResolveCoordThreadID(opts.CoordThreadID)
	}
	t3push := opts.Runtime == "t3" && !opts.NoT3Push && envdetect.CanT3PushForThread(coordThread)
	srv, err := New(opts.RunDir, opts.Runtime, t3push, coordThread)
	if err != nil {
		return nil, err
	}
	srv.onReady = opts.OnReady
	sigCh := make(chan os.Signal, 2)
	NotifyShutdown(sigCh)
	go func() {
		<-sigCh
		srv.Shutdown()
	}()
	err = srv.Serve(opts.Port, opts.IdleTimeout)
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return nil, err
	}
	si, _ := store.LoadServerInfo(opts.RunDir)
	return si, nil
}

// PidAlive reports whether the pid is still running.
func PidAlive(pid int) bool { return pidAlive(pid) }
