package jobs

import (
	"bytes"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/go-co-op/gocron/v2"
)

// Job is one scheduled task that Watch keeps in step with the settings files.
type Job struct {
	Name, Cron string
	Task       func()
}

// Run is a scheduled explo run: `explo --config <.env> <Flags>` at Schedule.
type Run struct{ Schedule, Flags string }

// Runs: one run per non-empty <NAME>_SCHEDULE, with <NAME>_FLAGS. A value in the container's env
// wins over the .env file's when it isn't empty, as start.sh did when it wrote these to cron.
func Runs(file map[string]string, environ []string) map[string]Run {
	env := map[string]string{}
	for k, v := range file {
		env[k] = v
	}
	for _, kv := range environ {
		if k, v, _ := strings.Cut(kv, "="); v != "" && (strings.HasSuffix(k, "_SCHEDULE") || strings.HasSuffix(k, "_FLAGS")) {
			env[k] = v
		}
	}
	runs := map[string]Run{}
	for k, v := range env {
		if name, ok := strings.CutSuffix(k, "_SCHEDULE"); ok && strings.TrimSpace(v) != "" {
			runs[name] = Run{strings.TrimSpace(v), env[name+"_FLAGS"]}
		}
	}
	return runs
}

const syncedTag = "synced"

// Watch registers build's jobs now, and again whenever one of files changes (checked every
// interval), so a saved schedule, an import or a hand edit of .env applies without a restart.
// The returned func stops watching.
func (j *Jobs) Watch(interval time.Duration, files []string, build func() []Job) (stop func()) {
	done := make(chan struct{})
	var last [][]byte
	check := func() {
		now := make([][]byte, len(files))
		for i, f := range files {
			now[i], _ = os.ReadFile(f) // a missing file reads as empty
		}
		if last != nil && equal(now, last) {
			return
		}
		last = now
		j.replace(build())
	}
	check()
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				check()
			}
		}
	}()
	return func() { close(done) }
}

// replace swaps every synced job for jobs. One job's bad cron is logged and skipped.
func (j *Jobs) replace(jobs []Job) {
	j.Scheduler.RemoveByTags(syncedTag)
	for _, job := range jobs {
		_, err := j.Scheduler.NewJob(gocron.CronJob(job.Cron, false), gocron.NewTask(job.Task),
			gocron.WithName(job.Name), gocron.WithTags(syncedTag),
			gocron.WithSingletonMode(gocron.LimitModeReschedule)) // a run still going isn't started twice
		if err != nil {
			slog.Warn("schedule: not registered", "job", job.Name, "cron", job.Cron, "err", err.Error())
			continue
		}
		slog.Info("schedule: registered", "job", job.Name, "cron", job.Cron)
	}
}

func equal(a, b [][]byte) bool {
	for i := range a {
		if !bytes.Equal(a[i], b[i]) {
			return false
		}
	}
	return true
}
