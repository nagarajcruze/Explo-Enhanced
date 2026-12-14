package run

import (
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"time"
)

var manualPoll = 5 * time.Second

// RunScheduled runs explo for a scheduled job and waits for it. Scheduled runs go one at a time,
// and not while a run started from the UI is going, so YouTube and Navidrome never get several
// runs at once. The output goes to the container log, as cron's did.
func (mr *ManualRun) RunScheduled(name, flags string) {
	mr.scheduled.Lock()
	defer mr.scheduled.Unlock()
	for mr.currentRunStatus().Running {
		time.Sleep(manualPoll)
	}
	cmd := exec.Command(mr.cfg.ExploPath, append([]string{"--config", mr.cfg.WebEnvPath}, strings.Fields(flags)...)...)
	cmd.Env = childEnv()
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	slog.Info("schedule: run started", "job", name, "flags", flags)
	if err := cmd.Run(); err != nil {
		slog.Warn("schedule: run failed", "job", name, "err", err.Error())
		return
	}
	slog.Info("schedule: run finished", "job", name)
}

// childEnv is this process's env without WEB_UI, so explo runs normally, not as a web server.
func childEnv() []string {
	env := make([]string, 0, len(os.Environ()))
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "WEB_UI=") {
			env = append(env, e)
		}
	}
	return env
}
