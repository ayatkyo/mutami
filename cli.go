package main

import (
	"bufio"
	"flag"
	"fmt"
	"log"
	"os"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
)

var stdin = bufio.NewReader(os.Stdin)

func runCommand(name string, args []string) bool {
	switch name {
	case "add":
		cmdAdd(args)
	case "remove":
		cmdRemove(args)
	case "forget":
		cmdForget(args)
	case "list":
		cmdList()
	case "prune":
		cmdPrune()
	case "status":
		status()
	case "version", "-version", "--version":
		fmt.Println(version())
	default:
		return false
	}
	return true
}

func isTerminal() bool {
	fi, err := os.Stdin.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// parseChoice parses "1,3", "2-4" or "all" into 0-based indexes.
func parseChoice(line string, n int) ([]int, error) {
	line = strings.TrimSpace(strings.ToLower(line))
	if line == "" || line == "q" {
		return nil, nil
	}
	var picked []int
	if line == "all" {
		for i := 0; i < n; i++ {
			picked = append(picked, i)
		}
		return picked, nil
	}
	for _, part := range strings.FieldsFunc(line, func(r rune) bool { return r == ',' || r == ' ' }) {
		lo, hi, isRange := strings.Cut(part, "-")
		a, err := strconv.Atoi(lo)
		b := a
		if err == nil && isRange {
			b, err = strconv.Atoi(hi)
		}
		if err != nil || a < 1 || b < a || b > n {
			return nil, fmt.Errorf("%q is not a number from 1 to %d", part, n)
		}
		for i := a; i <= b; i++ {
			if !slices.Contains(picked, i-1) {
				picked = append(picked, i-1)
			}
		}
	}
	slices.Sort(picked)
	return picked, nil
}

func pick(title string, items []string) []string {
	if !isTerminal() {
		log.Fatal("no folder given, and there is no terminal to pick from")
	}
	if len(items) == 0 {
		fmt.Println("nothing to pick from")
		return nil
	}
	fmt.Println(title + ":")
	for i, it := range items {
		fmt.Printf("  %d) %s\n", i+1, it)
	}
	for {
		fmt.Print("numbers (1,3 or 2-4 or all), empty to cancel: ")
		line, _ := stdin.ReadString('\n')
		idx, err := parseChoice(line, len(items))
		if err != nil {
			fmt.Println(err)
			continue
		}
		var out []string
		for _, i := range idx {
			out = append(out, items[i])
		}
		return out
	}
}

func confirm(question string) bool {
	fmt.Print(question + " [y/N] ")
	line, _ := stdin.ReadString('\n')
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(line)), "y")
}

func known() []string {
	dirs := candidates(defaultRoots(), listFile())
	for _, d := range readList(listFile()) {
		if !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	return dirs
}

func cmdAdd(args []string) {
	if len(args) == 0 {
		log.Fatal("usage: mutami add <dir>...   (use '.' for the current directory)")
	}
	for _, dir := range args {
		abs, err := add(listFile(), dir)
		if err != nil {
			log.Fatalf("add %s: %v", dir, err)
		}
		fmt.Println("registered", abs)
	}
}

func cmdForget(args []string) {
	if len(args) == 0 {
		args = pick("Folders to unregister (their files stay)", readList(listFile()))
	}
	for _, dir := range args {
		abs, err := forget(listFile(), dir)
		if err != nil {
			log.Fatalf("forget %s: %v", dir, err)
		}
		fmt.Println("unregistered", abs, "(files kept)")
	}
}

func cmdRemove(args []string) {
	fs := flag.NewFlagSet("remove", flag.ExitOnError)
	yes := fs.Bool("y", false, "do not ask for confirmation")
	fs.Parse(args)
	dirs := fs.Args()
	if len(dirs) == 0 {
		dirs = pick("Folders to DELETE", known())
	}
	if len(dirs) == 0 {
		return
	}
	if isTerminal() && !*yes {
		fmt.Printf("This deletes %d folder(s) and everything in them:\n", len(dirs))
		for _, d := range dirs {
			fmt.Println("  " + d)
		}
		if agentRunning() {
			fmt.Println("Your Mutagen agent is running: a folder may be syncing right now.")
		}
		if !confirm("Delete?") {
			fmt.Println("cancelled")
			return
		}
	}
	failed := false
	for _, dir := range dirs {
		abs, err := removeFolder(listFile(), defaultRoots(), dir, func(d string) { clean(d, false) })
		if err != nil {
			fmt.Printf("remove %s: %v\n", abs, err)
			failed = true
			continue
		}
		fmt.Println("removed", abs)
	}
	if failed {
		os.Exit(1)
	}
}

func cmdList() {
	now := candidates(defaultRoots(), listFile())
	for _, dir := range now {
		fmt.Println(dir)
	}
	for _, dir := range readList(listFile()) {
		if !slices.Contains(now, dir) {
			fmt.Printf("%s (registered, folder missing)\n", dir)
		}
	}
}

func cmdPrune() {
	dropped, err := prune(listFile())
	if err != nil {
		log.Fatalf("prune: %v", err)
	}
	for _, dir := range dropped {
		fmt.Printf("removed %s (folder missing)\n", dir)
	}
	if len(dropped) == 0 {
		fmt.Println("nothing to remove")
	}
}

func status() {
	if pid, ok := daemonPID(lockPath()); ok {
		fmt.Printf("mutami:         running (pid %d)\n", pid)
	} else {
		fmt.Println("mutami:         NOT running (nothing will be cleaned)")
	}
	if agentRunning() {
		fmt.Println("mutagen agent:  running (folders are kept)")
	} else {
		fmt.Println("mutagen agent:  not running (folders are cleaned after the wait)")
	}
	dirs := candidates(defaultRoots(), listFile())
	fmt.Printf("folders:        %d\n", len(dirs))
	for _, dir := range dirs {
		fmt.Println("  " + dir)
	}
}

func version() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "mutami (no build info)"
	}
	out := "mutami " + info.Main.Version
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			out += " commit " + s.Value[:min(12, len(s.Value))]
		case "vcs.modified":
			if s.Value == "true" {
				out += " (modified)"
			}
		}
	}
	return out + " " + info.GoVersion
}
