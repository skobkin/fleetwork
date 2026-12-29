package main

import (
	"bufio"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"fleetwork/internal/auth/ui"
)

// runMain makes the test binary behave as the program.
const runMain = "FLEETWORK_TEST_RUN_MAIN"

func TestMain(m *testing.M) {
	if os.Getenv(runMain) != "" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type process struct {
	cmd     *exec.Cmd
	address string
	lines   chan string
	exited  chan struct{}
}

func startProcess(t *testing.T) *process {
	t.Helper()
	hash, err := ui.HashPassword("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "serve")
	cmd.Env = []string{
		runMain + "=1", "FW_PUBLIC_URL=https://fw.example.com", "FW_PASSWORD_HASH=" + hash,
		"FW_DB_PATH=" + filepath.Join(t.TempDir(), "f.db"), "FW_LISTEN_ADDR=127.0.0.1:0",
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	p := &process{cmd: cmd, lines: make(chan string, 100), exited: make(chan struct{})}
	go func() {
		for scanner := bufio.NewScanner(stderr); scanner.Scan(); {
			p.lines <- scanner.Text()
		}
		_ = cmd.Wait()
		close(p.exited)
	}()
	listening := p.await(t, "msg=listening")
	p.address = regexp.MustCompile(`address=(\S+)`).FindStringSubmatch(listening)[1]

	return p
}

// await reads the log up to a line with text.
func (p *process) await(t *testing.T, text string) string {
	t.Helper()
	for {
		select {
		case line := <-p.lines:
			if strings.Contains(line, text) {
				return line
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("not logged: %s", text)
		}
	}
}

func (p *process) signal(t *testing.T, s os.Signal) {
	t.Helper()
	if err := p.cmd.Process.Signal(s); err != nil {
		t.Fatal(err)
	}
}

func TestSignalsShutDown(t *testing.T) {
	for _, s := range []os.Signal{syscall.SIGTERM, os.Interrupt} {
		p := startProcess(t)
		p.signal(t, s)
		p.await(t, "shutting down")
		<-p.exited
		if code := p.cmd.ProcessState.ExitCode(); code != 0 {
			t.Errorf("%v: exit %d", s, code)
		}
	}
}

func TestSecondSignalEndsTheProcess(t *testing.T) {
	p := startProcess(t)
	// A request that never completes holds the shutdown up.
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", p.address)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_, err = io.WriteString(conn, "POST /api/v1/login HTTP/1.1\r\nHost: fleetwork\r\nOrigin: https://fw.example.com\r\n"+
		"Content-Type: application/json\r\nContent-Length: 10\r\nExpect: 100-continue\r\n\r\n")
	if err != nil {
		t.Fatal(err)
	}
	if line, err := bufio.NewReader(conn).ReadString('\n'); err != nil || !strings.Contains(line, "100 Continue") {
		t.Fatalf("got %q %v", line, err)
	}

	p.signal(t, syscall.SIGTERM)
	p.await(t, "shutting down")
	// Sent again until it takes effect, as the program resets the signal a
	// moment after the first.
	for done := false; !done; {
		_ = p.cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-p.exited:
			done = true
		case <-time.After(10 * time.Millisecond):
		}
	}
	status, ok := p.cmd.ProcessState.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() || status.Signal() != syscall.SIGTERM {
		t.Errorf("the second signal was ignored: %v", p.cmd.ProcessState)
	}
}
