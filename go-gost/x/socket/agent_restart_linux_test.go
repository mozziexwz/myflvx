package socket

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// This subprocess stands in for the running agent. The rc-service double kills
// its entire process group, not merely a fake PID, while the real helper runs.
func TestAgentDetachedParent(t *testing.T) {
	dir := os.Getenv("FLVX_TEST_DETACH_ROOT")
	if dir == "" {
		t.Skip("subprocess helper")
	}
	binary := filepath.Join(dir, "agent")
	control := filepath.Join(dir, "rc-service")
	writeAgentFixture(t, control, "#!/bin/sh\nif [ \"$2\" = stop ]; then kill -TERM -"+strconv.Itoa(os.Getpid())+"; else echo started > "+shellQuote(filepath.Join(dir, "started"))+"; fi\n")
	reporter := &WebSocketReporter{upgradeBinaryPath: binary, detectAgentManager: func() (agentServiceManager, error) {
		return agentServiceManager{kind: "openrc", control: control, runner: "/bin/sh"}, nil
	}}
	response := routeAgentOperation(t, reporter, "RollbackAgent", nil)
	if !response.Success {
		t.Fatal(response.Message)
	}
	time.Sleep(15 * time.Second)
	t.Fatal("original agent was not stopped")
}

func TestOpenRCHelperSurvivesAgentProcessGroupStop(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "agent")
	writeAgentFixture(t, binary, "current")
	writeAgentFixture(t, binary+".old", "backup")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgentDetachedParent$", "-test.v")
	cmd.Env = append(os.Environ(), "FLVX_TEST_DETACH_ROOT="+dir)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	output, err := cmd.CombinedOutput()
	if err == nil || ctx.Err() != nil {
		t.Fatalf("parent termination = %v, timeout=%v, %s", err, ctx.Err(), output)
	}
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGTERM {
		t.Fatalf("parent did not receive SIGTERM: %v %s", err, output)
	}
	waitAgentFixture(t, filepath.Join(dir, "started"), "started\n")
	if readAgentFixture(t, binary) != "backup" || readAgentFixture(t, binary+".old") != "backup" {
		t.Fatal("rollback failed after parent termination")
	}
	fmt.Println("detached OpenRC helper survived original agent process-group SIGTERM")
}

// Exercise a real exec failure without touching the host shell.
func TestOpenRCCommandsCleanStageOnHelperExecFailure(t *testing.T) {
	for _, operation := range []string{"UpgradeAgent", "RollbackAgent"} {
		t.Run(operation, func(t *testing.T) {
			dir := t.TempDir()
			binary := filepath.Join(dir, "agent")
			writeAgentFixture(t, binary, "current")
			writeAgentFixture(t, binary+".old", "prior backup")
			missingShell := filepath.Join(dir, "missing-sh")
			reporter := &WebSocketReporter{upgradeBinaryPath: binary, detectAgentManager: func() (agentServiceManager, error) {
				return agentServiceManager{kind: "openrc", control: "rc-service", runner: missingShell}, nil
			}}
			fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/checksum" {
					fmt.Fprint(w, abcSHA256)
				} else {
					fmt.Fprint(w, "abc")
				}
			}))
			defer fixture.Close()
			response := routeAgentOperation(t, reporter, operation, map[string]string{"downloadUrl": fixture.URL + "/binary", "checksumUrl": fixture.URL + "/checksum"})
			if response.Success || !strings.Contains(response.Message, missingShell) || !strings.Contains(response.Message, "no such file") {
				t.Fatalf("expected real helper exec failure, got %+v", response)
			}
			if readAgentFixture(t, binary) != "current" {
				t.Fatal("live binary changed")
			}
			backup := "prior backup"
			if operation == "UpgradeAgent" {
				backup = "current"
			}
			if readAgentFixture(t, binary+".old") != backup {
				t.Fatal("unexpected backup contents")
			}
			matches, err := filepath.Glob(filepath.Join(dir, ".flux-agent-*"))
			if err != nil || len(matches) != 0 {
				t.Fatalf("rollback staging residue: %v %v", matches, err)
			}
			if _, err := os.Stat(binary + ".new"); !os.IsNotExist(err) {
				t.Fatalf("upgrade staging residue: %v", err)
			}
		})
	}
}

func TestAgentCommandsManagerLaunch(t *testing.T) {
	for _, operation := range []string{"UpgradeAgent", "RollbackAgent"} {
		for _, mode := range []string{"systemd", "openrc", "missing", "rejected"} {
			t.Run(operation+"/"+mode, func(t *testing.T) {
				dir := t.TempDir()
				binary := filepath.Join(dir, "flux 'agent")
				log := filepath.Join(dir, "events")
				writeAgentFixture(t, binary, "current")
				writeAgentFixture(t, binary+".old", "backup")
				control := filepath.Join(dir, "manager")
				writeAgentFixture(t, control, "#!/bin/sh\nprintf '%s\\n' \"$*\" >> "+shellQuote(log)+"\n")
				runner := filepath.Join(dir, "runner")
				writeAgentFixture(t, runner, "#!/bin/sh\nshift\n\"$@\" >/dev/null 2>&1 &\n")
				if mode == "rejected" {
					writeAgentFixture(t, runner, "#!/bin/sh\necho rejected >&2\nexit 9\n")
				}
				reporter := &WebSocketReporter{upgradeBinaryPath: binary, detectAgentManager: func() (agentServiceManager, error) {
					return detectAgentServiceManager(mode == "openrc", mode != "missing", func(name string) (string, error) {
						if mode == "missing" {
							return "", os.ErrNotExist
						}
						if name == "systemd-run" {
							return runner, nil
						}
						return control, nil
					})
				}}
				fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/checksum" {
						fmt.Fprint(w, abcSHA256)
					} else {
						fmt.Fprint(w, "abc")
					}
				}))
				defer fixture.Close()
				response := routeAgentOperation(t, reporter, operation, map[string]string{"downloadUrl": fixture.URL + "/binary", "checksumUrl": fixture.URL + "/checksum"})
				if mode == "missing" || mode == "rejected" {
					if response.Success {
						t.Fatal("accepted failed manager launch")
					}
					if readAgentFixture(t, binary) != "current" {
						t.Fatal("live binary mutated")
					}
					if mode == "missing" && readAgentFixture(t, binary+".old") != "backup" {
						t.Fatal("backup mutated before manager validation")
					}
					matches, _ := filepath.Glob(filepath.Join(dir, ".flux-agent-*"))
					if len(matches) != 0 {
						t.Fatalf("staging residue %v", matches)
					}
					if _, err := os.Stat(binary + ".new"); !os.IsNotExist(err) {
						t.Fatal("upgrade residue")
					}
					return
				}
				if !response.Success {
					t.Fatal(response.Message)
				}
				want, backup := "abc", "current"
				if operation == "RollbackAgent" {
					want, backup = "backup", "backup"
				}
				waitAgentFixture(t, binary, want)
				events := "stop flux_agent\nstart flux_agent\n"
				if mode == "openrc" {
					events = "flux_agent stop\nflux_agent start\n"
				}
				waitAgentFixture(t, log, events)
				if readAgentFixture(t, binary+".old") != backup {
					t.Fatal("wrong backup")
				}
			})
		}
	}
}

func TestAgentRestartScriptFailureOrdering(t *testing.T) {
	for _, mode := range []string{"stop", "replace"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			binary := filepath.Join(dir, "agent")
			staged := filepath.Join(dir, "staged")
			log := filepath.Join(dir, "events")
			writeAgentFixture(t, binary, "current")
			writeAgentFixture(t, staged, "replacement")
			control := filepath.Join(dir, "rc-service")
			script := "#!/bin/sh\necho \"$*\" >> " + shellQuote(log) + "\n"
			if mode == "stop" {
				script += "[ \"$2\" != stop ]\n"
			}
			writeAgentFixture(t, control, script)
			if mode == "replace" {
				writeAgentFixture(t, filepath.Join(dir, "mv"), "#!/bin/sh\nexit 23\n")
				t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
			}
			cmd := exec.Command("/bin/sh", "-c", buildManagedAgentRestartScript(agentServiceManager{kind: "openrc", control: control}, staged, binary, true))
			if err := cmd.Run(); err == nil {
				t.Fatal("expected failed stop/replacement")
			}
			if readAgentFixture(t, binary) != "current" {
				t.Fatal("changed binary after failure")
			}
			want := "flux_agent stop\n"
			if mode == "replace" {
				want += "flux_agent start\n"
			}
			if readAgentFixture(t, log) != want {
				t.Fatalf("wrong sequence %q", readAgentFixture(t, log))
			}
			if _, err := os.Stat(staged); !os.IsNotExist(err) {
				t.Fatal("staging residue")
			}
		})
	}
}

func TestAgentRestartScriptRejectsDirectoryDestination(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "agent")
	staged := filepath.Join(dir, "stage")
	if err := os.Mkdir(binary, 0755); err != nil {
		t.Fatal(err)
	}
	writeAgentFixture(t, staged, "replacement")
	script := buildManagedAgentRestartScript(agentServiceManager{kind: "openrc", control: "/usr/bin/true"}, staged, binary, false)
	if err := exec.Command("/bin/sh", "-c", script).Run(); err == nil {
		t.Fatal("accepted directory destination")
	}
	entries, err := os.ReadDir(binary)
	if err != nil || len(entries) != 0 {
		t.Fatalf("binary moved inside directory: %v %v", entries, err)
	}
}
