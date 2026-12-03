package adapter

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"time"
)

// ProcessController starts, stops and restarts the merchant application, so the
// fault injector can model the "process killed mid-handler" fault: kill the app
// between committing a capture and fulfilling the order, then restart it and
// check the merchant recovers to a consistent state.
type ProcessController interface {
	Start() error
	Stop() error
	Restart() error
	Running() bool
}

// Process is an exec-based ProcessController. It launches a command (the merchant
// app) and can SIGKILL and relaunch it. The command should be configured to
// point at the sim's base URL via its own environment/flags.
type Process struct {
	Args []string      // argv, e.g. ["python", "app.py"]
	Dir  string        // working directory
	Env  []string      // extra environment, "K=V"
	Kill time.Duration // grace period before SIGKILL on Stop (0 = immediate kill)

	mu  sync.Mutex
	cmd *exec.Cmd
}

// Start launches the process if not already running.
func (p *Process) Start() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cmd != nil {
		return nil
	}
	if len(p.Args) == 0 {
		return fmt.Errorf("adapter: Process has no Args")
	}
	cmd := exec.Command(p.Args[0], p.Args[1:]...)
	cmd.Dir = p.Dir
	cmd.Env = append(os.Environ(), p.Env...)
	cmd.Stdout = os.Stderr // merchant logs go to our stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("adapter: starting %v: %w", p.Args, err)
	}
	p.cmd = cmd
	return nil
}

// Stop kills the process (SIGKILL after the optional grace period), modelling an
// abrupt crash. It returns nil if nothing is running.
func (p *Process) Stop() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stopLocked()
}

func (p *Process) stopLocked() error {
	if p.cmd == nil || p.cmd.Process == nil {
		return nil
	}
	proc := p.cmd.Process
	if p.Kill > 0 {
		_ = proc.Signal(os.Interrupt)
		done := make(chan struct{})
		go func() { p.cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(p.Kill):
			_ = proc.Kill()
		}
	} else {
		_ = proc.Kill()
		p.cmd.Wait()
	}
	p.cmd = nil
	return nil
}

// Restart stops then starts the process.
func (p *Process) Restart() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	_ = p.stopLocked()
	return p.startLocked()
}

func (p *Process) startLocked() error {
	cmd := exec.CommandContext(context.Background(), p.Args[0], p.Args[1:]...)
	cmd.Dir = p.Dir
	cmd.Env = append(os.Environ(), p.Env...)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("adapter: starting %v: %w", p.Args, err)
	}
	p.cmd = cmd
	return nil
}

// Running reports whether the process is currently started.
func (p *Process) Running() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cmd != nil
}
