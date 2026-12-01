package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type roots []string

func (r *roots) String() string     { return strings.Join(*r, ",") }
func (r *roots) Set(v string) error { *r = append(*r, v); return nil }

func main() {
	if os.Geteuid() == 0 {
		log.Fatal("run mutami as the user who owns the folders, not as root")
	}
	if len(os.Args) > 1 && runCommand(os.Args[1], os.Args[2:]) {
		return
	}

	wait := flag.Duration("wait", 20*time.Minute, "how long the agent may be gone before folders are cleaned")
	interval := flag.Duration("interval", 30*time.Second, "check interval")
	dryRun := flag.Bool("dry-run", false, "only log what would be cleaned")
	var extra roots
	flag.Var(&extra, "root", "extra folder whose subfolders are cleaned (repeatable)")
	flag.Parse()

	// A dry run deletes nothing, so it may run alongside a live instance.
	if !*dryRun {
		lock, pid, err := lockDaemon(lockPath())
		if errors.Is(err, errBusy) {
			log.Fatalf("mutami is already running (pid %d); see 'mutami status'", pid)
		} else if err != nil {
			log.Fatalf("lock: %v", err)
		}
		defer lock.Close()
	}

	all := append(defaultRoots(), extra...)
	c := &cleaner{
		wait:  *wait,
		scan:  func() ([]string, bool) { return candidates(all, listFile()), agentRunning() },
		clean: func(dir string) { clean(dir, *dryRun) },
		seen:  map[string]time.Time{},
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	log.Printf("roots %s, list %s (wait %s, interval %s, dry-run %t)", strings.Join(all, " "), listFile(), *wait, *interval, *dryRun)
	c.tick(time.Now())
	for t := time.NewTicker(*interval); ; {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			c.tick(now)
		}
	}
}

// A lock file ensures one instance per user; the kernel frees it on exit.

var errBusy = errors.New("already running")

func lockPath() string { return filepath.Join(filepath.Dir(listFile()), "mutami.lock") }

func readPID(f *os.File) int {
	b := make([]byte, 32)
	n, _ := f.ReadAt(b, 0)
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b[:n])))
	return pid
}

func lockDaemon(path string) (*os.File, int, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, 0, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, 0, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		pid := readPID(f)
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, pid, errBusy
		}
		return nil, 0, err
	}
	f.Truncate(0)
	f.WriteAt([]byte(strconv.Itoa(os.Getpid())+"\n"), 0)
	return f, 0, nil
}

func daemonPID(path string) (int, bool) {
	f, err := os.Open(path)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err == nil {
		syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		return 0, false
	}
	return readPID(f), true
}
