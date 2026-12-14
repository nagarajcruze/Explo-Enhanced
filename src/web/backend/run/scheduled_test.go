package run

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"explo/src/web/backend/app"
)

// fakeExplo is an explo that logs "start <args>", waits a moment, then logs "end <args>".
func fakeExplo(t *testing.T) (path, log string) {
	dir := t.TempDir()
	path, log = filepath.Join(dir, "explo"), filepath.Join(dir, "runs.log")
	script := "#!/bin/sh\necho \"start $* web_ui=$WEB_UI\" >> " + log + "\nsleep 0.2\necho \"end $*\" >> " + log + "\n"
	if err := os.WriteFile(path, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	return path, log
}

// Scheduled runs go one at a time, so ten playlists due at 04:00 don't hit YouTube at once.
func TestScheduledRunsGoOneAtATime(t *testing.T) {
	explo, log := fakeExplo(t)
	t.Setenv("WEB_UI", "true")
	mr := NewManualRun(app.Config{ExploPath: explo, WebEnvPath: "/data/.env"})

	var wg sync.WaitGroup
	for _, flags := range []string{"--playlist custom-a", "--playlist custom-b", "--upgrade"} {
		wg.Go(func() { mr.RunScheduled("job", flags) })
	}
	wg.Wait()

	data, _ := os.ReadFile(log)
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 6 {
		t.Fatalf("runs:\n%s", data)
	}
	for i := 0; i < 6; i += 2 { // every start is followed by its own end
		if !strings.HasPrefix(lines[i], "start --config /data/.env ") || !strings.HasPrefix(lines[i+1], "end ") {
			t.Fatalf("runs overlapped:\n%s", data)
		}
		if !strings.HasSuffix(lines[i], " web_ui=") {
			t.Fatalf("the run must not start as a web server: %s", lines[i])
		}
	}
	if !strings.Contains(string(data), "start --config /data/.env --playlist custom-a ") {
		t.Fatalf("flags not passed:\n%s", data)
	}
}

// A scheduled run waits while a run started from the UI is going.
func TestScheduledRunWaitsForAManualRun(t *testing.T) {
	explo, log := fakeExplo(t)
	manualPoll = 10 * time.Millisecond
	mr := NewManualRun(app.Config{ExploPath: explo, WebEnvPath: "/data/.env"})
	mr.state.running = true // a manual run is going
	done := make(chan struct{})
	go func() { mr.RunScheduled("job", "--upgrade"); close(done) }()

	time.Sleep(100 * time.Millisecond)
	if data, _ := os.ReadFile(log); len(data) != 0 {
		t.Fatalf("started during a manual run:\n%s", data)
	}
	mr.state.mu.Lock()
	mr.state.running = false
	mr.state.mu.Unlock()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("never started after the manual run ended")
	}
}
