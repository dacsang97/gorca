package sshhost

import (
	"bufio"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

// ConfigHosts lists the Hosts the user's ~/.ssh/config names, without its patterns. ssh itself
// reads the rest of the config when it connects to one.
func ConfigHosts() []orcarpc.SSHConfigHost {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	return configHosts(filepath.Join(home, ".ssh", "config"), home)
}

func configHosts(path, home string) []orcarpc.SSHConfigHost {
	r := configReader{home: home, seen: map[string]int{}}
	r.read(path, 0)
	return r.hosts
}

type configReader struct {
	home    string
	hosts   []orcarpc.SSHConfigHost
	seen    map[string]int
	current []int // the hosts whose block is being read
}

func (r *configReader) read(path string, depth int) {
	f, err := os.Open(path)
	if err != nil || depth > 8 {
		return
	}
	defer f.Close()
	for lines := bufio.NewScanner(f); lines.Scan(); {
		key, words := configLine(lines.Text())
		if len(words) == 0 {
			continue
		}
		switch key {
		case "include":
			for _, pattern := range words {
				if rest, ok := strings.CutPrefix(pattern, "~/"); ok {
					pattern = filepath.Join(r.home, rest)
				} else if !filepath.IsAbs(pattern) {
					pattern = filepath.Join(r.home, ".ssh", pattern)
				}
				files, _ := filepath.Glob(pattern)
				for _, file := range files {
					r.read(file, depth+1)
				}
			}
		case "match":
			r.current = nil
		case "host":
			r.current = nil
			for _, alias := range words {
				if strings.ContainsAny(alias, "*?!") {
					continue
				}
				i, ok := r.seen[strings.ToLower(alias)]
				if !ok {
					i = len(r.hosts)
					r.seen[strings.ToLower(alias)] = i
					r.hosts = append(r.hosts, orcarpc.SSHConfigHost{Alias: alias})
				}
				r.current = append(r.current, i)
			}
		case "hostname", "user", "port":
			// The first value given counts, as in ssh.
			for _, i := range r.current {
				h := &r.hosts[i]
				switch {
				case key == "hostname" && h.Host == "":
					h.Host = strings.ReplaceAll(words[0], "%h", h.Alias)
				case key == "user" && h.Username == "":
					h.Username = words[0]
				case key == "port" && h.Port == 0:
					h.Port, _ = strconv.Atoi(words[0])
				}
			}
		}
	}
}

// configLine splits a line into its lower-case keyword and arguments, which may be quoted.
func configLine(line string) (key string, words []string) {
	line = strings.TrimSpace(line)
	if line == "" || line[0] == '#' {
		return "", nil
	}
	end := strings.IndexAny(line, " \t=")
	if end < 0 {
		return "", nil
	}
	key, line = strings.ToLower(line[:end]), strings.TrimSpace(line[end:])
	line = strings.TrimSpace(strings.TrimPrefix(line, "="))
	for line != "" && line[0] != '#' {
		var word string
		if line[0] == '"' {
			word, line, _ = strings.Cut(line[1:], `"`)
		} else if end := strings.IndexAny(line, " \t"); end >= 0 {
			word, line = line[:end], line[end:]
		} else {
			word, line = line, ""
		}
		words = append(words, word)
		line = strings.TrimSpace(line)
	}
	return key, words
}
