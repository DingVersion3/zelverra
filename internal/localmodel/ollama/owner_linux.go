//go:build linux

package ollama

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// checkListener closes the start-up race on Linux: between picking a free
// port and Ollama binding it, another program on this computer could take
// the port and answer as Ollama. It confirms that every socket listening
// on port belongs to the process pid, by matching the socket inodes in
// /proc/net/tcp and tcp6 to pid's open files.
func checkListener(port, pid int) error {
	inodes, err := listenInodes(port)
	if err != nil {
		return err
	}
	if len(inodes) == 0 {
		return fmt.Errorf("%w: nothing listens on port %d", errNotOwner, port)
	}
	owned, err := socketInodes(pid)
	if err != nil {
		return err
	}
	for _, ino := range inodes {
		if !owned[ino] {
			return fmt.Errorf("%w (port %d)", errNotOwner, port)
		}
	}
	return nil
}

// tcpListen is the state of a listening socket in /proc/net/tcp.
const tcpListen = "0A"

// listenInodes returns the inodes of the sockets listening on port, on
// any address, IPv4 or IPv6.
func listenInodes(port int) ([]string, error) {
	want := fmt.Sprintf(":%04X", port)
	var inodes []string
	for _, name := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		f, err := os.Open(name)
		if errors.Is(err, os.ErrNotExist) && name == "/proc/net/tcp6" {
			continue // no IPv6
		}
		if err != nil {
			return nil, fmt.Errorf("read the listening sockets: %w", err)
		}
		sc := bufio.NewScanner(f)
		sc.Scan() // header
		for sc.Scan() {
			// sl local_address rem_address st tx_queue:rx_queue tr:tm->when retrnsmt uid timeout inode
			fields := strings.Fields(sc.Text())
			if len(fields) < 10 || fields[3] != tcpListen || !strings.HasSuffix(fields[1], want) {
				continue
			}
			inodes = append(inodes, fields[9])
		}
		err = sc.Err()
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("read the listening sockets: %w", err)
		}
	}
	return inodes, nil
}

// socketInodes returns the inodes of the sockets pid has open.
func socketInodes(pid int) (map[string]bool, error) {
	dir := filepath.Join("/proc", strconv.Itoa(pid), "fd")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read ollama's open files: %w", err)
	}
	owned := map[string]bool{}
	for _, e := range entries {
		link, err := os.Readlink(filepath.Join(dir, e.Name()))
		if err != nil {
			continue // closed meanwhile
		}
		if ino, ok := strings.CutPrefix(link, "socket:["); ok {
			owned[strings.TrimSuffix(ino, "]")] = true
		}
	}
	return owned, nil
}
