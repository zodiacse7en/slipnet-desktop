package engine

import (
	"os/exec"
	"runtime"

	"github.com/zodiacse7en/slipnet-desktop/internal/logx"
)

// keepAwake mirrors the Android "keep awake" toggle: while a tunnel is up, the
// machine should not suspend and drop the session. There is no portable API for
// this in Go, so the platform's own helper is used and the feature degrades to a
// no-op where none exists.
type keepAwake struct {
	log *logx.Logger
	cmd *exec.Cmd
}

func newKeepAwake(log *logx.Logger) *keepAwake { return &keepAwake{log: log} }

// start launches the inhibitor. It is safe to call repeatedly.
func (k *keepAwake) start() {
	if k == nil || k.cmd != nil {
		return
	}
	var name string
	var args []string
	switch runtime.GOOS {
	case "linux":
		// systemd-inhibit blocks until its child exits, so a long sleep is used
		// as the token holder; the process is killed in stop().
		name = "systemd-inhibit"
		args = []string{"--what=sleep:idle:handle-lid-switch", "--why=SlipNet tunnel is active", "--mode=block", "sleep", "2147483647"}
	case "darwin":
		name = "caffeinate"
		args = []string{"-i", "-s"}
	default:
		// Windows needs SetThreadExecutionState, which is a syscall rather than a
		// helper binary; the tunnel simply reconnects after a resume there.
		return
	}
	if _, err := exec.LookPath(name); err != nil {
		k.log.Debugf("%s is unavailable, keeping the machine awake is disabled", name)
		return
	}
	cmd := exec.Command(name, args...)
	if err := cmd.Start(); err != nil {
		k.log.Warnf("could not start %s: %v", name, err)
		return
	}
	k.cmd = cmd
	k.log.Debugf("system suspend blocked via %s", name)
	// Reap the process so it never lingers as a zombie if it exits on its own.
	go func() { _ = cmd.Wait() }()
}

// stop releases the inhibitor.
func (k *keepAwake) stop() {
	if k == nil || k.cmd == nil {
		return
	}
	if k.cmd.Process != nil {
		_ = k.cmd.Process.Kill()
	}
	k.cmd = nil
}
