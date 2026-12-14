package jobs

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func TestRuns(t *testing.T) {
	file := map[string]string{
		"WEEKLY_JAMS_SCHEDULE": "30 0 * * 1", "WEEKLY_JAMS_FLAGS": "--playlist weekly-jams",
		"TOP_TAMIL_SCHEDULE": "0 4 * * *", "TOP_TAMIL_FLAGS": "--playlist custom-92f86e9d",
		"DAILY_JAMS_SCHEDULE": "", "DAILY_JAMS_FLAGS": "--playlist daily-jams", // "Never": no run
		"UPGRADE_SCHEDULE": "0 2 * * *", "UPGRADE_FLAGS": "--upgrade",
		"FRESH_RELEASES_DAYS": "30",
	}
	// The container's env wins over the file when set, as start.sh did; an empty one doesn't.
	environ := []string{"UPGRADE_SCHEDULE=0 5 * * *", "WEEKLY_JAMS_SCHEDULE=", "CRON_SCHEDULE=0 6 * * *", "PATH=/bin"}
	want := map[string]Run{
		"WEEKLY_JAMS": {"30 0 * * 1", "--playlist weekly-jams"},
		"TOP_TAMIL":   {"0 4 * * *", "--playlist custom-92f86e9d"},
		"UPGRADE":     {"0 5 * * *", "--upgrade"},
		"CRON":        {"0 6 * * *", ""}, // the old single CRON_SCHEDULE: a plain run
	}
	if got := Runs(file, environ); !maps.Equal(got, want) {
		t.Fatalf("Runs:\n got %v\nwant %v", got, want)
	}
}

// Watch registers the jobs at once, and again whenever a watched file changes: no restart.
func TestWatchFollowsTheFiles(t *testing.T) {
	env := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(env, []byte("A_SCHEDULE=0 4 * * *\n"), 0600); err != nil {
		t.Fatal(err)
	}
	j := NewJobs()
	j.Start()
	t.Cleanup(func() { _ = j.Scheduler.Shutdown() })

	var builds atomic.Int32
	build := func() []Job {
		builds.Add(1)
		data, _ := os.ReadFile(env)
		var out []Job
		for name, r := range Runs(map[string]string{"A_SCHEDULE": string(data[len("A_SCHEDULE="):])}, nil) {
			out = append(out, Job{Name: name, Cron: r.Schedule, Task: func() {}})
		}
		return out
	}
	names := func() []string {
		var n []string
		for _, job := range j.Scheduler.Jobs() {
			n = append(n, job.Name())
		}
		return n
	}
	stop := j.Watch(10*time.Millisecond, []string{env, filepath.Join(t.TempDir(), "missing.json")}, build)
	t.Cleanup(stop)
	waitFor(t, func() bool { return slices.Equal(names(), []string{"A"}) })

	// Unchanged files: nothing is rebuilt.
	time.Sleep(50 * time.Millisecond)
	if builds.Load() != 1 {
		t.Fatalf("rebuilt %d times with no change", builds.Load())
	}
	// "Never": the job goes away.
	if err := os.WriteFile(env, []byte("A_SCHEDULE=\n"), 0600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(names()) == 0 })
	// A bad cron is skipped; the other jobs still run.
	if err := os.WriteFile(env, []byte("A_SCHEDULE=not a cron\n"), 0600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return builds.Load() == 3 })
	if len(names()) != 0 {
		t.Fatalf("bad cron registered: %v", names())
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("timed out")
}

// Busy: a download waits while its playlist's refresh is queued or running, up to a limit.
func TestBusyWait(t *testing.T) {
	busyPoll = time.Millisecond
	var b Busy
	if !b.Wait("custom-a", time.Second) {
		t.Fatal("nothing held: no wait")
	}
	release := b.Hold("custom-a")
	go func() { time.Sleep(30 * time.Millisecond); release() }()
	start := time.Now()
	if !b.Wait("custom-a", time.Second) || time.Since(start) < 25*time.Millisecond {
		t.Fatal("must wait until released")
	}
	defer b.Hold("custom-b")()
	if b.Wait("custom-b", 20*time.Millisecond) {
		t.Fatal("must give up after the limit")
	}
	if !b.Wait("custom-a", time.Second) {
		t.Fatal("another name doesn't block")
	}
}
