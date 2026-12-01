package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

const runRoot = "/run/user"

func home() string {
	h, _ := os.UserHomeDir()
	return h
}

func defaultRoots() []string {
	return []string{
		filepath.Join(home(), ".mutami"),
		filepath.Join(runRoot, strconv.Itoa(os.Getuid()), ".mutami"),
	}
}

func listFile() string {
	dir := os.Getenv("XDG_STATE_HOME")
	if dir == "" {
		dir = filepath.Join(home(), ".local", "state")
	}
	return filepath.Join(dir, "mutami", "folders")
}

// protected folders (home and its ancestors) are never registered or cleaned.
func protected(dir string) bool {
	return inside(dir, home())
}

func isDir(path string) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.IsDir()
}

func candidates(roots []string, file string) []string {
	var dirs []string
	for _, root := range roots {
		entries, _ := os.ReadDir(root)
		for _, e := range entries {
			if e.IsDir() { // excludes symlinks
				dirs = append(dirs, filepath.Join(root, e.Name()))
			}
		}
	}
	for _, dir := range readList(file) {
		if filepath.IsAbs(dir) && !protected(dir) && isDir(dir) && !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	return dirs
}

func readList(file string) []string {
	f, err := os.Open(file)
	if err != nil {
		return nil
	}
	defer f.Close()
	var dirs []string
	for s := bufio.NewScanner(f); s.Scan(); {
		if line := strings.TrimSpace(s.Text()); line != "" && !strings.HasPrefix(line, "#") {
			dirs = append(dirs, line)
		}
	}
	return dirs
}

// update edits the list under a lock. Entries outlive their folder on purpose.
func update(file string, change func([]string) []string) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(file+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}

	var kept []string
	for _, dir := range change(readList(file)) {
		if !slices.Contains(kept, dir) {
			kept = append(kept, dir)
		}
	}
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, []byte(strings.Join(kept, "\n")+"\n"), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, file)
}

func add(file, dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if protected(abs) {
		return "", fmt.Errorf("%s is your home folder or above it", abs)
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(abs); err != nil || real != abs {
		return "", fmt.Errorf("%s goes through a symlink; give the real path", abs)
	}
	if err := safeDir(uint32(os.Getuid()), abs); err != nil {
		return "", err
	}
	return abs, update(file, func(l []string) []string { return append(l, abs) })
}

func forget(file, dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	return abs, update(file, func(l []string) []string {
		return slices.DeleteFunc(l, func(d string) bool { return d == abs })
	})
}

func prune(file string) (dropped []string, err error) {
	err = update(file, func(l []string) []string {
		return slices.DeleteFunc(l, func(d string) bool {
			if isDir(d) {
				return false
			}
			dropped = append(dropped, d)
			return true
		})
	})
	return dropped, err
}

func removeFolder(file string, roots []string, dir string, del func(string)) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	managed := slices.Contains(candidates(roots, file), abs)
	registered := slices.Contains(readList(file), abs)
	switch {
	case !managed && !registered:
		return abs, errors.New("not inside a root and not registered: mutami only deletes folders you gave it")
	case managed:
		del(abs)
		if isDir(abs) {
			return abs, errors.New("could not delete it (see the log above)")
		}
	}
	if registered {
		_, err = forget(file, abs)
	}
	return abs, err
}
