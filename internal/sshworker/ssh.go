package sshworker

import (
	"os"
	"regexp"
	"strings"
	"sync"
)

type Target struct {
	Destination string
	Port        string
}

var hostPortRE = regexp.MustCompile(`^(.*):(\d+)$`)

func ParseTarget(target string) Target {
	trimmed := strings.TrimSpace(target)
	match := hostPortRE.FindStringSubmatch(trimmed)
	if len(match) != 3 {
		return Target{Destination: trimmed}
	}
	destination, port := match[1], match[2]
	if validPortDestination(destination) {
		return Target{Destination: destination, Port: port}
	}
	return Target{Destination: trimmed}
}

func Args(host, command, configPath string) []string {
	target := ParseTarget(host)
	args := []string{}
	if configPath == "" {
		configPath = os.Getenv("SYMPHONY_SSH_CONFIG")
	}
	if configPath != "" {
		args = append(args, "-F", configPath)
	}
	args = append(args, "-T")
	if target.Port != "" {
		args = append(args, "-p", target.Port)
	}
	args = append(args, target.Destination, RemoteShellCommand(command))
	return args
}

func RemoteShellCommand(command string) string {
	return "bash -lc " + shellEscape(command)
}

func validPortDestination(destination string) bool {
	return destination != "" && (!strings.Contains(destination, ":") || bracketedHost(destination))
}

func bracketedHost(destination string) bool {
	return strings.Contains(destination, "[") && strings.Contains(destination, "]")
}

func shellEscape(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

type Pool struct {
	hosts    []string
	capacity int
	inUse    map[string]int
	mu       sync.Mutex
}

func NewPool(hosts []string, capacity int) *Pool {
	if capacity <= 0 {
		capacity = 1
	}
	return &Pool{hosts: append([]string(nil), hosts...), capacity: capacity, inUse: map[string]int{}}
}

func (p *Pool) Acquire(preferred string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.hosts) == 0 {
		return "", true
	}
	if preferred != "" && p.inUse[preferred] < p.capacity && p.hasHost(preferred) {
		p.inUse[preferred]++
		return preferred, true
	}
	if preferred != "" {
		return "", false
	}
	for _, host := range p.hosts {
		if p.inUse[host] < p.capacity {
			p.inUse[host]++
			return host, true
		}
	}
	return "", false
}

func (p *Pool) Release(host string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if host == "" {
		return
	}
	if p.inUse[host] > 0 {
		p.inUse[host]--
	}
}

func (p *Pool) hasHost(host string) bool {
	for _, candidate := range p.hosts {
		if candidate == host {
			return true
		}
	}
	return false
}

func RemoteCodexCommand(host, workspacePath, codexCommand, configPath string) string {
	remote := "cd " + shellEscape(workspacePath) + " && " + codexCommand
	args := Args(host, remote, configPath)
	escaped := make([]string, 0, len(args)+1)
	escaped = append(escaped, "ssh")
	for _, arg := range args {
		escaped = append(escaped, shellEscape(arg))
	}
	return strings.Join(escaped, " ")
}
