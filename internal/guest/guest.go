// Package guest is the helper that runs inside a sandbox: reaper, user switch,
// process-tree kill and file operations. The sandbox's own kernel checks it.
package guest

import (
	"archive/tar"
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

func Main(args []string) {
	if len(args) == 0 {
		die(errors.New("guest: missing command"))
	}
	var err error
	switch args[0] {
	case "init":
		if _, err := os.Stat("/tmp"); err != nil {
			os.Mkdir("/tmp", 0o777)
			os.Chmod("/tmp", 0o777|os.ModeSticky)
		}
		if dir := os.Getenv("SBX_PROXY_DIR"); dir != "" { // any user may listen there
			if os.MkdirAll(dir, 0o755) == nil {
				os.Chmod(dir, 0o777|os.ModeSticky)
			}
		}
		go serve()
		reap()
	case "spawn":
		err = spawn()
	case "connect":
		err = connect(args[1])
	case "setup":
		err = setup(args[1])
	case "exec":
		err = execAs(args[1:])
	case "kill":
		err = kill(args[1], args[2])
	case "file":
		err = file(args[1:])
	default:
		err = fmt.Errorf("guest: unknown command %q", args[0])
	}
	if err != nil {
		die(err)
	}
}

// setup writes the files that the platform mounts in a Job and a sandbox does not
// see. They are ordinary files of the sandbox: it may edit them, forks keep them.
func setup(workdir string) error {
	os.MkdirAll(workdir, 0o755) // as Docker does; when it cannot be, commands say why
	files := map[string]string{}
	if err := json.NewDecoder(os.Stdin).Decode(&files); err != nil {
		return err
	}
	for path, content := range files {
		if p, ok := strings.CutPrefix(path, ">>"); ok { // add to it, if it exists
			if f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0); err == nil {
				_, err = f.WriteString(content)
				if err := errors.Join(err, f.Close()); err != nil {
					return err
				}
			}
			continue
		}
		if p, ok := strings.CutPrefix(path, "?"); ok { // keep one that exists
			if _, err := os.Lstat(p); err == nil {
				continue
			}
			path = p
		}
		os.Remove(path) // maybe a link
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func die(err error) {
	fmt.Fprintln(os.Stderr, err)
	if errors.Is(err, fs.ErrNotExist) {
		os.Exit(44)
	}
	os.Exit(1)
}

func reap() {
	c := make(chan os.Signal, 16)
	signal.Notify(c, syscall.SIGCHLD, syscall.SIGTERM, syscall.SIGINT)
	for range c {
		for {
			if pid, err := syscall.Wait4(-1, nil, syscall.WNOHANG, nil); pid <= 0 || err != nil {
				break
			}
		}
	}
}

func lookup(path, key string, col int) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	for sc := bufio.NewScanner(f); sc.Scan(); {
		if p := strings.Split(sc.Text(), ":"); len(p) > col && p[col] == key {
			return p
		}
	}
	return nil
}

// become switches to "name|uid[:group|gid]" with the groups of /etc/group.
func become(user string) error {
	if user == "" || user == "root" || user == "0" {
		return nil
	}
	name, group, hasGroup := strings.Cut(user, ":")
	pw := lookup("/etc/passwd", name, 0)
	if pw == nil {
		pw = lookup("/etc/passwd", name, 2)
	}
	uid, gid, home := -1, 0, "/"
	if len(pw) > 5 {
		var err, gerr error
		uid, err = strconv.Atoi(pw[2])
		gid, gerr = strconv.Atoi(pw[3])
		if err != nil || gerr != nil { // must not end up as root
			return fmt.Errorf("/etc/passwd: bad ids for %q", name)
		}
		name, home = pw[0], pw[5]
	} else if n, err := strconv.Atoi(name); err == nil {
		uid = n
	} else {
		return fmt.Errorf("unknown user %q", name)
	}
	groups := []int{}
	if hasGroup {
		gr := lookup("/etc/group", group, 0)
		if gr == nil {
			n, err := strconv.Atoi(group)
			if err != nil {
				return fmt.Errorf("unknown group %q", group)
			}
			gid = n
		} else {
			n, err := strconv.Atoi(gr[2])
			if err != nil {
				return fmt.Errorf("/etc/group: bad id for %q", group)
			}
			gid = n
		}
	} else if raw, err := os.ReadFile("/etc/group"); err == nil {
		for _, l := range strings.Split(string(raw), "\n") {
			if p := strings.Split(l, ":"); len(p) > 3 {
				for _, m := range strings.Split(p[3], ",") {
					if m == name {
						if n, err := strconv.Atoi(p[2]); err == nil {
							groups = append(groups, n)
						}
					}
				}
			}
		}
	}
	if err := syscall.Setgroups(append(groups, gid)); err != nil {
		return err
	}
	if err := syscall.Setgid(gid); err != nil {
		return err
	}
	if err := syscall.Setuid(uid); err != nil {
		return err
	}
	os.Setenv("HOME", home)
	os.Setenv("USER", name)
	os.Setenv("LOGNAME", name)
	return nil
}

func execAs(args []string) error {
	f := flag.NewFlagSet("exec", flag.ExitOnError)
	user, tty := f.String("user", "", ""), f.Bool("tty", false, "")
	f.Parse(args)
	argv := f.Args()
	if *tty {
		return runTTY(*user, argv)
	}
	if err := become(*user); err != nil {
		return err
	}
	bin, err := exec.LookPath(argv[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(127)
	}
	return syscall.Exec(bin, argv, os.Environ())
}

func kill(sig, pid string) error {
	n := map[string]syscall.Signal{"KILL": 9, "TERM": 15, "INT": 2, "HUP": 1, "QUIT": 3, "USR1": 10, "USR2": 12, "STOP": 19, "CONT": 18}[strings.TrimPrefix(sig, "SIG")]
	if n == 0 {
		return fmt.Errorf("unknown signal %q", sig)
	}
	root, err := strconv.Atoi(pid)
	if err != nil {
		return err
	}
	// Descendants by parent, and orphans by session or group.
	seen := map[int]bool{root: true}
	for again := true; again; {
		again = false
		dirs, _ := os.ReadDir("/proc")
		for _, d := range dirs {
			p, err := strconv.Atoi(d.Name())
			if err != nil || seen[p] || p == 1 {
				continue
			}
			raw, err := os.ReadFile("/proc/" + d.Name() + "/stat")
			if err != nil {
				continue
			}
			s := strings.Fields(string(raw[strings.LastIndexByte(string(raw), ')')+1:]))
			ppid, _ := strconv.Atoi(s[1])
			pgrp, _ := strconv.Atoi(s[2])
			sess, _ := strconv.Atoi(s[3])
			if seen[ppid] || seen[pgrp] || seen[sess] {
				seen[p], again = true, true
				if n == syscall.SIGKILL {
					syscall.Kill(p, syscall.SIGSTOP) // no new children while we walk
				}
			}
		}
	}
	for p := range seen {
		syscall.Kill(p, n)
	}
	return nil
}

type entry struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Type   string `json:"type"`
	Size   int64  `json:"size"`
	Mode   string `json:"mode"`
	UID    uint32 `json:"uid"`
	GID    uint32 `json:"gid"`
	MTime  int64  `json:"mtime"`
	MilliS int64  `json:"mtime_ms"`
	Target string `json:"target,omitempty"`
}

func describe(path string, fi os.FileInfo) entry {
	e := entry{Name: fi.Name(), Path: path, Size: fi.Size(), Mode: fmt.Sprintf("%04o", fi.Sys().(*syscall.Stat_t).Mode&0o7777), MTime: fi.ModTime().Unix(), MilliS: fi.ModTime().UnixMilli(), Type: "other"}
	st := fi.Sys().(*syscall.Stat_t)
	e.UID, e.GID = st.Uid, st.Gid
	switch {
	case fi.Mode().IsRegular():
		e.Type = "file"
	case fi.IsDir():
		e.Type = "dir"
	case fi.Mode()&os.ModeSymlink != 0:
		e.Type = "symlink"
		e.Target, _ = os.Readlink(path)
	}
	return e
}

func file(args []string) error {
	f := flag.NewFlagSet("file", flag.ExitOnError)
	user, mode := f.String("user", "", ""), f.String("mode", "", "")
	off, length := f.Int64("offset", 0, ""), f.Int64("length", -1, "")
	final, recursive := f.Int64("truncate-to", -1, "the size of the file in the end"), f.Bool("recursive", true, "")
	trunc, follow := f.Bool("truncate", true, ""), f.Bool("follow", false, "")
	f.Parse(args)
	op, path := f.Arg(0), f.Arg(1)
	if err := become(*user); err != nil {
		return err
	}
	buf := make([]byte, 1<<20)
	switch op {
	case "read":
		h, err := os.Open(path)
		if err != nil {
			return err
		}
		if fi, err := h.Stat(); err == nil && fi.IsDir() {
			return fmt.Errorf("%s is a directory", path)
		}
		if _, err := h.Seek(*off, io.SeekStart); *off > 0 && err != nil {
			return err
		}
		var r io.Reader = h
		if *length >= 0 {
			r = io.LimitReader(h, *length)
		}
		_, err = io.CopyBuffer(struct{ io.Writer }{os.Stdout}, struct{ io.Reader }{r}, buf)
		return err
	case "write":
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		fl := os.O_WRONLY | os.O_CREATE
		if *trunc {
			fl |= os.O_TRUNC
		}
		h, err := os.OpenFile(path, fl, 0o644)
		if err != nil {
			return err
		}
		if _, err := h.Seek(*off, io.SeekStart); err != nil {
			return err
		}
		if _, err := io.CopyBuffer(struct{ io.Writer }{h}, struct{ io.Reader }{os.Stdin}, buf); err != nil {
			return err
		}
		if *final >= 0 {
			if err := h.Truncate(*final); err != nil {
				return err
			}
		}
		if *mode != "" {
			m, err := strconv.ParseUint(*mode, 8, 32)
			if err != nil {
				return err
			}
			if err := syscall.Fchmod(int(h.Fd()), uint32(m)); err != nil {
				return err
			}
		}
		return h.Close()
	case "stat":
		stat := os.Lstat
		if *follow {
			stat = os.Stat
		}
		fi, err := stat(path)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(describe(path, fi))
	case "list":
		ds, err := os.ReadDir(path)
		if err != nil {
			return err
		}
		out := make([]entry, 0, len(ds))
		for _, d := range ds {
			if fi, err := d.Info(); err == nil {
				out = append(out, describe(filepath.Join(path, d.Name()), fi))
			}
		}
		return json.NewEncoder(os.Stdout).Encode(out)
	case "mkdir":
		return os.MkdirAll(path, 0o755)
	case "delete":
		if _, err := os.Lstat(path); err != nil {
			return err
		}
		if !*recursive {
			return os.Remove(path)
		}
		return os.RemoveAll(path)
	case "tar":
		return pack(path, buf)
	case "untar":
		return unpack(path, buf)
	}
	return fmt.Errorf("unknown file operation %q", op)
}

func pack(root string, buf []byte) error {
	root, err := filepath.EvalSymlinks(root) // the walk does not follow a link
	if err != nil {
		return err
	}
	fi, err := os.Stat(root)
	if err != nil {
		return err
	}
	base := root
	if !fi.IsDir() {
		base = filepath.Dir(root)
	}
	bw := bufio.NewWriterSize(os.Stdout, 1<<20)
	t := tar.NewWriter(bw)
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(base, p)
		if rel == "." {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil // vanished
		}
		if fi.Mode()&(os.ModeSocket|os.ModeDevice|os.ModeNamedPipe) != 0 {
			return nil
		}
		link := ""
		if fi.Mode()&os.ModeSymlink != 0 {
			link, _ = os.Readlink(p)
		}
		h, err := tar.FileInfoHeader(fi, link)
		if err != nil {
			return err
		}
		h.Name = rel
		if err := t.WriteHeader(h); err != nil || !fi.Mode().IsRegular() {
			return err
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.CopyBuffer(struct{ io.Writer }{t}, io.LimitReader(f, h.Size), buf)
		return err
	})
	if err != nil {
		return err
	}
	if err := t.Close(); err != nil {
		return err
	}
	return bw.Flush()
}

// unpack keeps modes; files belong to the calling user. os.Root keeps every
// entry below the target directory.
func unpack(dir string, buf []byte) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	t := tar.NewReader(bufio.NewReaderSize(os.Stdin, 1<<20))
	for {
		h, err := t.Next()
		if err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		name := filepath.Clean(h.Name)
		if name == "." {
			continue
		}
		if d := filepath.Dir(name); d != "." {
			if err := root.MkdirAll(d, 0o755); err != nil {
				return err
			}
		}
		perm := os.FileMode(h.Mode & 0o777)
		switch h.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(name, perm); err != nil {
				return err
			}
		case tar.TypeSymlink:
			root.Remove(name)
			if err := root.Symlink(h.Linkname, name); err != nil {
				return err
			}
		case tar.TypeLink:
			root.Remove(name)
			if err := root.Link(filepath.Clean(h.Linkname), name); err != nil {
				return err
			}
		case tar.TypeReg:
			f, err := root.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
			if err != nil {
				return err
			}
			_, err = io.CopyBuffer(struct{ io.Writer }{f}, t, buf)
			f.Chmod(perm)
			f.Close()
			if err != nil {
				return err
			}
			root.Chtimes(name, h.ModTime, h.ModTime)
		}
	}
}
