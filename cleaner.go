package main

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type cleaner struct {
	wait  time.Duration
	scan  func() (dirs []string, active bool)
	clean func(dir string)
	seen  map[string]time.Time // last time an agent was observed, per folder
}

func (c *cleaner) tick(now time.Time) {
	dirs, active := c.scan()
	for _, dir := range dirs {
		if _, ok := c.seen[dir]; !ok {
			log.Printf("tracking %s", dir)
			c.seen[dir] = now
		}
	}

	for dir, last := range c.seen {
		if !slices.Contains(dirs, dir) { // removed or unregistered
			delete(c.seen, dir)
			continue
		}
		if active {
			c.seen[dir] = now
			continue
		}
		if now.Sub(last) < c.wait {
			continue
		}
		// Re-scan immediately before deleting to avoid acting on stale state.
		dirs, active = c.scan()
		if active {
			log.Printf("agent is back, keeping %s", dir)
			c.seen[dir] = now
			continue
		}
		if !slices.Contains(dirs, dir) {
			delete(c.seen, dir)
			continue
		}
		log.Printf("no agent for %s, cleaning %s", now.Sub(last).Round(time.Second), dir)
		c.clean(dir)
		if _, err := os.Lstat(dir); err != nil {
			delete(c.seen, dir)
		} else {
			c.seen[dir] = now // refused, failed or dry run: retry after another full wait
		}
	}
}

const agentName = "mutagen-agent"

func uidOf(pid string) (uint32, bool) {
	data, err := os.ReadFile("/proc/" + pid + "/status")
	if err != nil {
		return 0, false
	}
	_, rest, _ := strings.Cut(string(data), "\nUid:")
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return 0, false
	}
	n, err := strconv.ParseUint(fields[0], 10, 32)
	return uint32(n), err == nil
}

// agentRunning matches argv[0] only, so mentions in arguments are ignored.
func agentRunning() bool {
	dirs, _ := filepath.Glob("/proc/[0-9]*")
	for _, d := range dirs {
		cmdline, err := os.ReadFile(d + "/cmdline")
		if err != nil {
			continue
		}
		argv0, _, _ := strings.Cut(string(cmdline), "\x00")
		if uid, ok := uidOf(filepath.Base(d)); ok && int(uid) == os.Getuid() && strings.Contains(argv0, agentName) {
			return true
		}
	}
	return false
}

func inside(dir, path string) bool {
	return path == dir || strings.HasPrefix(path, dir+string(os.PathSeparator))
}

func procsInside(dir string) []int {
	var pids []int
	dirs, _ := filepath.Glob("/proc/[0-9]*")
	for _, d := range dirs {
		pid, err := strconv.Atoi(filepath.Base(d))
		if err != nil || pid == 1 || pid == os.Getpid() {
			continue
		}
		if owner, ok := uidOf(filepath.Base(d)); !ok || int(owner) != os.Getuid() {
			continue
		}
		if cwd, err := os.Readlink(d + "/cwd"); err == nil && inside(dir, cwd) {
			pids = append(pids, pid)
		}
	}
	return pids
}

func stopProcs(dir string) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		pids := procsInside(dir)
		for _, pid := range pids {
			syscall.Kill(pid, sig)
		}
		for i := 0; len(pids) > 0 && i < 15; i++ {
			time.Sleep(200 * time.Millisecond)
			pids = procsInside(dir)
		}
	}
}

// safeDir rejects symlinks and directories not owned by uid.
func safeDir(uid uint32, dir string) error {
	for _, p := range []string{filepath.Dir(dir), dir} {
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if st, ok := fi.Sys().(*syscall.Stat_t); !fi.IsDir() || !ok || st.Uid != uid {
			return fmt.Errorf("%s is not a directory owned by uid %d", p, uid)
		}
	}
	return nil
}

func clean(dir string, dryRun bool) {
	if err := safeDir(uint32(os.Getuid()), dir); err != nil || protected(dir) {
		log.Printf("refusing %s: not a real folder of yours, or your home", dir)
		return
	}
	stopped := len(procsInside(dir))
	if dryRun {
		log.Printf("dry-run: would stop %d processes and clean %s", stopped, dir)
		return
	}
	stopProcs(dir)

	cmd := exec.Command("/bin/rm", "-rf", "--one-file-system", "--", dir)
	cmd.Dir = "/"
	if out, err := cmd.CombinedOutput(); err != nil {
		log.Printf("clean %s: %v: %s", dir, err, strings.TrimSpace(string(out)))
		return
	}
	log.Printf("cleaned %s (stopped %d processes)", dir, stopped)
}
