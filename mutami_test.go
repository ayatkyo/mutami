package main

import (
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"
)

type fake struct {
	dirs    []string
	active  bool
	cleaned []string
}

func (f *fake) cleaner(wait time.Duration) *cleaner {
	return &cleaner{
		wait: wait,
		scan: func() ([]string, bool) { return f.dirs, f.active },
		clean: func(dir string) {
			f.cleaned = append(f.cleaned, dir)
			os.RemoveAll(dir)
		},
		seen: map[string]time.Time{},
	}
}

func TestWaitLifecycle(t *testing.T) {
	root := t.TempDir()
	a, b := filepath.Join(root, "proj-a"), filepath.Join(root, "proj-b")
	os.Mkdir(a, 0o755)
	os.Mkdir(b, 0o755)

	f := &fake{dirs: []string{a, b}, active: true}
	c := f.cleaner(20 * time.Minute)
	t0 := time.Unix(1_000_000, 0)
	tick := func(at time.Duration, wantCleaned int) {
		t.Helper()
		c.tick(t0.Add(at))
		if len(f.cleaned) != wantCleaned {
			t.Fatalf("at %s: cleaned %v, want %d", at, f.cleaned, wantCleaned)
		}
	}

	tick(0, 0)
	if len(c.seen) != 2 {
		t.Fatalf("seen = %v, want both folders", c.seen)
	}
	tick(3*time.Hour, 0) // agent running: nothing is cleaned
	tick(10*time.Hour, 0)

	// Once the agent is gone, both folders are cleaned after exactly one wait.
	f.active = false
	tick(10*time.Hour+time.Minute, 0)
	tick(10*time.Hour+19*time.Minute, 0)
	tick(10*time.Hour+21*time.Minute, 2)
	if len(c.seen) != 0 {
		t.Errorf("seen = %v, want empty", c.seen)
	}
}

func TestAgentReturnsInsideWait(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "proj")
	os.Mkdir(dir, 0o755)

	f := &fake{dirs: []string{dir}, active: true}
	c := f.cleaner(20 * time.Minute)
	t0 := time.Unix(1_000_000, 0)

	c.tick(t0)
	f.active = false
	c.tick(t0.Add(19 * time.Minute))
	f.active = true
	c.tick(t0.Add(25 * time.Minute)) // agent returns: the wait restarts
	f.active = false
	c.tick(t0.Add(44 * time.Minute))
	if len(f.cleaned) != 0 {
		t.Fatal("cleaned before a full wait without an agent")
	}
	c.tick(t0.Add(46 * time.Minute))
	if len(f.cleaned) != 1 {
		t.Fatalf("cleaned %v, want one", f.cleaned)
	}
}

func TestMissingFolderIsForgotten(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "proj")
	os.Mkdir(dir, 0o755)
	f := &fake{dirs: []string{dir}, active: true}
	c := f.cleaner(time.Minute)
	t0 := time.Unix(1_000_000, 0)
	c.tick(t0)
	os.Remove(dir)
	f.dirs, f.active = nil, false
	c.tick(t0.Add(time.Hour))
	if len(c.seen) != 0 || len(f.cleaned) != 0 {
		t.Errorf("seen=%v cleaned=%v, want nothing", c.seen, f.cleaned)
	}
}

func TestUnregisteredFolderIsForgotten(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "proj")
	os.Mkdir(dir, 0o755)
	f := &fake{dirs: []string{dir}, active: true}
	c := f.cleaner(time.Minute)
	t0 := time.Unix(1_000_000, 0)
	c.tick(t0)
	f.dirs, f.active = nil, false // folder unregistered, agent gone
	c.tick(t0.Add(time.Hour))
	if len(c.seen) != 0 || len(f.cleaned) != 0 {
		t.Errorf("seen=%v cleaned=%v: an unregistered folder must never be cleaned", c.seen, f.cleaned)
	}
}

func TestInside(t *testing.T) {
	dir := "/run/user/1003/app1"
	cases := map[string]bool{
		dir:                             true,
		dir + "/src":                    true,
		"/run/user/1003/app10":          false,
		"/run/user/1003":                false,
		"/run/user/1003/app1 (deleted)": false,
	}
	for path, want := range cases {
		if got := inside(dir, path); got != want {
			t.Errorf("inside(%q) = %t, want %t", path, got, want)
		}
	}
}

func TestSafeDirRejectsSymlink(t *testing.T) {
	uid := currentUID(t)
	root := t.TempDir()
	real := filepath.Join(root, "real")
	link := filepath.Join(root, "link")
	os.Mkdir(real, 0o755)
	os.Symlink(real, link)

	if err := safeDir(uid, real); err != nil {
		t.Errorf("own directory refused: %v", err)
	}
	if err := safeDir(uid, link); err == nil {
		t.Error("symlink must be refused")
	}
	if err := safeDir(uid+1, real); err == nil {
		t.Error("directory of another uid must be refused")
	}
}

func currentUID(t *testing.T) uint32 {
	t.Helper()
	cur, err := user.Current()
	if err != nil {
		t.Skip(err)
	}
	n, _ := strconv.ParseUint(cur.Uid, 10, 32)
	return uint32(n)
}

// tmp returns a temp dir with no symlinks in its path (macOS /var is one).
func tmp(t *testing.T) string {
	t.Helper()
	real, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return real
}

func TestCandidates(t *testing.T) {
	d := tmp(t)
	t.Setenv("HOME", filepath.Join(d, "home"))
	root := filepath.Join(d, "root")
	app, other := filepath.Join(root, "app"), filepath.Join(d, "elsewhere")
	os.MkdirAll(app, 0o755)
	os.MkdirAll(filepath.Join(app, "deeper"), 0o755)
	os.Mkdir(other, 0o755)
	os.WriteFile(filepath.Join(root, "file"), nil, 0o644)
	os.Symlink(app, filepath.Join(root, "link"))

	file := filepath.Join(d, "list")
	os.WriteFile(file, []byte("# comment\n"+other+"\n"+app+"\nrelative/path\n"+filepath.Join(d, "missing")+"\n"+os.Getenv("HOME")+"\n"), 0o600)
	os.MkdirAll(os.Getenv("HOME"), 0o755)

	got := candidates([]string{root}, file)
	want := []string{app, other}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v: only real subfolders of roots and registered folders (once each)", got, want)
	}
}

func TestAddRemove(t *testing.T) {
	d := tmp(t)
	t.Setenv("HOME", filepath.Join(d, "home"))
	file := filepath.Join(d, "state", "folders")
	a, b := filepath.Join(d, "a"), filepath.Join(d, "deep", "b")

	if _, err := add(file, a); err != nil {
		t.Fatal(err)
	}
	if _, err := add(file, b); err != nil {
		t.Fatal(err)
	}
	add(file, a)
	if got := readList(file); !slices.Equal(got, []string{a, b}) {
		t.Fatalf("list = %v", got)
	}
	if _, err := forget(file, a); err != nil {
		t.Fatal(err)
	}
	if got := readList(file); !slices.Equal(got, []string{b}) {
		t.Errorf("after forget: %v", got)
	}
	// A registration outlives its folder: once recreated, it is cleaned again.
	os.Remove(b)
	add(file, a)
	if got := readList(file); !slices.Equal(got, []string{b, a}) {
		t.Errorf("a missing folder must stay registered, got %v", got)
	}
	if got := candidates(nil, file); !slices.Equal(got, []string{a}) {
		t.Errorf("a missing folder is not a candidate, got %v", got)
	}
	os.Mkdir(b, 0o755)
	if got := candidates(nil, file); !slices.Equal(got, []string{b, a}) {
		t.Errorf("recreated folder must be a candidate again, got %v", got)
	}
}

func TestAddRefuses(t *testing.T) {
	d := tmp(t)
	h := filepath.Join(d, "home")
	t.Setenv("HOME", h)
	os.MkdirAll(filepath.Join(h, "projects"), 0o755)
	file := filepath.Join(d, "list")

	for _, dir := range []string{h, d, "/"} {
		if _, err := add(file, dir); err == nil {
			t.Errorf("%s (home or above) must be refused", dir)
		}
	}
	if _, err := add(file, filepath.Join(h, "projects")); err != nil {
		t.Errorf("a folder inside home is fine: %v", err)
	}
	real := filepath.Join(d, "real")
	os.Mkdir(real, 0o755)
	os.Symlink(real, filepath.Join(d, "link"))
	if _, err := add(file, filepath.Join(d, "link")); err == nil {
		t.Error("a symlink must be refused")
	}
	if _, err := add(file, filepath.Join(d, "link", "sub")); err == nil {
		t.Error("a path through a symlink must be refused")
	}
}

func TestPrune(t *testing.T) {
	d := tmp(t)
	t.Setenv("HOME", filepath.Join(d, "home"))
	file := filepath.Join(d, "list")
	a, b := filepath.Join(d, "a"), filepath.Join(d, "b")
	add(file, a)
	add(file, b)
	os.Remove(b)

	dropped, err := prune(file)
	if err != nil || !slices.Equal(dropped, []string{b}) {
		t.Fatalf("dropped %v, err %v", dropped, err)
	}
	if got := readList(file); !slices.Equal(got, []string{a}) {
		t.Errorf("list after prune = %v", got)
	}
	if dropped, _ := prune(file); len(dropped) != 0 {
		t.Errorf("second prune dropped %v", dropped)
	}
}

func TestRemoveFolder(t *testing.T) {
	d := tmp(t)
	t.Setenv("HOME", filepath.Join(d, "home"))
	file := filepath.Join(d, "list")
	root := filepath.Join(d, "root")
	inRoot, reg, stranger := filepath.Join(root, "a"), filepath.Join(d, "reg"), filepath.Join(d, "stranger")
	for _, p := range []string{inRoot, stranger} {
		os.MkdirAll(p, 0o755)
	}
	add(file, reg)
	del := func(p string) { os.RemoveAll(p) }

	if _, err := removeFolder(file, []string{root}, stranger, del); err == nil || !isDir(stranger) {
		t.Error("a folder mutami does not manage must be refused and kept")
	}
	if _, err := removeFolder(file, []string{root}, inRoot, del); err != nil || isDir(inRoot) {
		t.Errorf("root folder: err %v, still there %t", err, isDir(inRoot))
	}
	if _, err := removeFolder(file, []string{root}, reg, del); err != nil || isDir(reg) {
		t.Errorf("registered folder: err %v, still there %t", err, isDir(reg))
	}
	if got := readList(file); len(got) != 0 {
		t.Errorf("the entry must go with the folder, list = %v", got)
	}
	// A registered folder that is already gone is only unregistered.
	add(file, reg)
	os.Remove(reg)
	if _, err := removeFolder(file, []string{root}, reg, del); err != nil || len(readList(file)) != 0 {
		t.Errorf("gone folder: err %v, list %v", err, readList(file))
	}
}

func TestParseChoice(t *testing.T) {
	ok := map[string][]int{"1": {0}, "1,3": {0, 2}, "2-4": {1, 2, 3}, "all": {0, 1, 2, 3, 4}, "3 1 3": {0, 2}, "": nil, "q": nil}
	for in, want := range ok {
		got, err := parseChoice(in, 5)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%q: got %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"0", "6", "x", "3-2", "1-9", "-1"} {
		if _, err := parseChoice(in, 5); err == nil {
			t.Errorf("%q must be rejected", in)
		}
	}
}

func TestLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "mutami.lock")
	if _, ok := daemonPID(path); ok {
		t.Fatal("no lock file yet: nothing is running")
	}
	f, _, err := lockDaemon(path)
	if err != nil {
		t.Fatal(err)
	}
	if pid, ok := daemonPID(path); !ok || pid != os.Getpid() {
		t.Errorf("daemonPID = %d, %t; want our own pid", pid, ok)
	}
	if _, pid, err := lockDaemon(path); !errors.Is(err, errBusy) || pid != os.Getpid() {
		t.Errorf("second lock: pid %d, err %v; want errBusy with the holder's pid", pid, err)
	}
	f.Close() // simulates the kernel releasing the lock on process exit
	if _, ok := daemonPID(path); ok {
		t.Error("lock must be free once the holder is gone")
	}
	if f, _, err := lockDaemon(path); err != nil {
		t.Errorf("relock after release: %v", err)
	} else {
		f.Close()
	}
}
