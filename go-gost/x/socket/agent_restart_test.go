package socket

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func routeAgentOperation(t *testing.T, reporter *WebSocketReporter, operation string, data interface{}) CommandResponse {
	t.Helper()
	peer := make(chan *websocket.Conn, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err == nil {
			peer <- c
		}
	}))
	defer server.Close()
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	reader := <-peer
	defer reader.Close()
	reporter.ctx = context.Background()
	reporter.conn = c
	reporter.connected = true
	reporter.routeCommand(CommandMessage{Type: operation, RequestId: "restart-request", Data: data})
	reader.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		var response CommandResponse
		if err := reader.ReadJSON(&response); err != nil {
			t.Fatal(err)
		}
		if response.Type == operation+"Response" {
			if response.RequestId != "restart-request" {
				t.Fatalf("request id lost: %s", response.RequestId)
			}
			return response
		}
	}
}

func TestRollbackAgentStagesBackupBeforeRestart(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "flux_agent")
	for path, body := range map[string]string{binary: "current", binary + ".old": "backup"} {
		if err := os.WriteFile(path, []byte(body), 0755); err != nil {
			t.Fatal(err)
		}
	}
	called := false
	reporter := &WebSocketReporter{upgradeBinaryPath: binary, startUpgradeRestart: func(staged, dest string) error {
		called = true
		body, err := os.ReadFile(staged)
		if err != nil || string(body) != "backup" || staged == binary+".old" || dest != binary {
			t.Fatalf("bad rollback staging: %s %s %q %v", staged, dest, body, err)
		}
		return os.Rename(staged, dest)
	}}
	response := routeAgentOperation(t, reporter, "RollbackAgent", nil)
	if !response.Success || !called {
		t.Fatalf("rollback failed: called=%v %s", called, response.Message)
	}
	body, err := os.ReadFile(binary + ".old")
	if err != nil || string(body) != "backup" {
		t.Fatalf("backup consumed: %q %v", body, err)
	}
}

func TestAgentServiceManagerDetection(t *testing.T) {
	for _, tc := range []struct {
		name            string
		alpine, systemd bool
		tools           string
		want            string
	}{
		{"alpine shim", true, true, "rc-service systemctl systemd-run", "openrc"},
		{"alpine missing openrc", true, true, "systemctl systemd-run", ""},
		{"systemd", false, true, "rc-service systemctl systemd-run", "systemd"},
		{"missing runner", false, true, "systemctl", ""},
		{"openrc fallback", false, false, "rc-service", "openrc"},
		{"unmanaged", false, false, "systemctl systemd-run", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager, err := detectAgentServiceManager(tc.alpine, tc.systemd, func(name string) (string, error) {
				if strings.Contains(" "+tc.tools+" ", " "+name+" ") {
					return name, nil
				}
				return "", os.ErrNotExist
			})
			if manager.kind != tc.want || (err != nil) != (tc.want == "") {
				t.Fatalf("manager=%+v err=%v", manager, err)
			}
		})
	}
}

func writeAgentFixture(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0755); err != nil {
		t.Fatal(err)
	}
}
func readAgentFixture(t *testing.T, path string) string {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}
func waitAgentFixture(t *testing.T, path, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		body, _ := os.ReadFile(path)
		if string(body) == want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	body, _ := os.ReadFile(path)
	t.Fatalf("%s = %q, want %q", path, body, want)
}

func TestUpgradeAgentBackupFailurePreservesExistingBackup(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "agent")
	writeAgentFixture(t, binary+".old", "prior")
	called := false
	reporter := &WebSocketReporter{upgradeBinaryPath: binary, startUpgradeRestart: func(string, string) error { called = true; return nil }}
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/checksum" {
			fmt.Fprint(w, abcSHA256)
		} else {
			fmt.Fprint(w, "abc")
		}
	}))
	defer fixture.Close()
	response := routeAgentOperation(t, reporter, "UpgradeAgent", map[string]string{"downloadUrl": fixture.URL + "/binary", "checksumUrl": fixture.URL + "/checksum"})
	if response.Success || called {
		t.Fatal("upgrade accepted without backup")
	}
	if readAgentFixture(t, binary+".old") != "prior" {
		t.Fatal("backup lost")
	}
	if matches, err := filepath.Glob(filepath.Join(dir, ".flux-agent-*")); err != nil || len(matches) != 0 {
		t.Fatal("staging residue")
	}
}

func TestRollbackAgentRejectsDirectoryDestination(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "agent")
	if err := os.Mkdir(binary, 0755); err != nil {
		t.Fatal(err)
	}
	writeAgentFixture(t, binary+".old", "backup")
	called := false
	reporter := &WebSocketReporter{upgradeBinaryPath: binary, startUpgradeRestart: func(string, string) error { called = true; return nil }}
	response := routeAgentOperation(t, reporter, "RollbackAgent", nil)
	if response.Success || called {
		t.Fatal("accepted directory destination")
	}
	if readAgentFixture(t, binary+".old") != "backup" {
		t.Fatal("changed backup")
	}
	entries, err := os.ReadDir(binary)
	if err != nil || len(entries) != 0 {
		t.Fatalf("destination changed: %v %v", entries, err)
	}
}

func TestOpenRCRestartNeverCleansSystemdLegacyService(t *testing.T) {
	script := buildManagedAgentRestartScript(agentServiceManager{kind: "openrc", control: "rc-service"}, "staged", "binary", true)
	for _, forbidden := range []string{"systemctl", "gost", "daemon-reload", "/etc/systemd"} {
		if strings.Contains(script, forbidden) {
			t.Fatalf("OpenRC helper contains %s: %s", forbidden, script)
		}
	}
}
