package yaamon

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// testConfig writes a config file with a fresh database and returns its
// path.
func testConfig(t *testing.T, extra string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	body := fmt.Sprintf("db:\n  path: %s\nastdb:\n  path: \"\"\n  update: false\nlog:\n  level: error\n%s",
		filepath.Join(dir, "yaamon.db"), extra)
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

// resetFlags puts every flag back to its default, since cobra keeps flag
// values between Execute calls.
func resetFlags(c *cobra.Command) {
	for _, fs := range []*pflag.FlagSet{c.Flags(), c.PersistentFlags()} {
		fs.VisitAll(func(f *pflag.Flag) {
			_ = f.Value.Set(f.DefValue)
			f.Changed = false
		})
	}
	for _, sc := range c.Commands() {
		resetFlags(sc)
	}
}

// run executes the CLI with args and returns what it printed.
func run(t *testing.T, cfg string, args ...string) (string, error) {
	t.Helper()
	resetFlags(rootCmd)
	var out bytes.Buffer
	rootCmd.SetOut(&out)
	rootCmd.SetErr(&out)
	rootCmd.SetArgs(append([]string{"--config", cfg}, args...))
	err := rootCmd.Execute()
	return out.String(), err
}

// mustRun runs the CLI and fails the test unless it succeeds and prints
// want.
func mustRun(t *testing.T, cfg, want string, args ...string) string {
	t.Helper()
	out, err := run(t, cfg, args...)
	if err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	if !strings.Contains(out, want) {
		t.Fatalf("%v printed %q, want %q", args, out, want)
	}
	return out
}

// mustFail runs the CLI and fails the test unless the error contains want.
func mustFail(t *testing.T, cfg, want string, args ...string) {
	t.Helper()
	_, err := run(t, cfg, args...)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("%v: err = %v, want %q", args, err, want)
	}
}

// stubPassword makes promptPassword return pw (or err).
func stubPassword(t *testing.T, pw string, err error) {
	t.Helper()
	old := readPassword
	readPassword = func() ([]byte, error) { return []byte(pw), err }
	t.Cleanup(func() { readPassword = old })
}

func TestUserCommands(t *testing.T) {
	cfg := testConfig(t, "")

	mustRun(t, cfg, "Created user root (id=1, permission=superuser)",
		"user", "add", "root", "-P", "superuser", "-p", "secret-one")
	stubPassword(t, "secret-two", nil)
	mustRun(t, cfg, "Created user bob", "user", "add", "bob")
	mustFail(t, cfg, "invalid permission level", "user", "add", "eve", "-P", "god", "-p", "password1")
	mustFail(t, cfg, "create user", "user", "add", "bob", "-p", "password1")

	out := mustRun(t, cfg, "USERNAME", "user", "list")
	if !strings.Contains(out, "root") || !strings.Contains(out, "readonly") {
		t.Errorf("user list:\n%s", out)
	}

	mustRun(t, cfg, "Password updated for bob", "user", "passwd", "bob", "-p", "secret-three")
	mustRun(t, cfg, "Password updated for bob", "user", "passwd", "bob")
	mustFail(t, cfg, "not found", "user", "passwd", "nobody", "-p", "password1")

	mustRun(t, cfg, "updated to admin", "user", "permission", "bob", "-P", "admin")
	mustFail(t, cfg, "invalid permission level", "user", "permission", "bob", "-P", "god")
	mustFail(t, cfg, "not found", "user", "permission", "nobody", "-P", "admin")

	mustFail(t, cfg, "last superuser", "user", "delete", "root")
	mustRun(t, cfg, "Deleted user bob", "user", "delete", "bob")
	mustFail(t, cfg, "not found", "user", "delete", "bob")
	mustRun(t, cfg, "Created user root2", "user", "add", "root2", "-P", "superuser", "-p", "password1")
	mustRun(t, cfg, "Deleted user root", "user", "delete", "root")
}

func TestPromptPassword(t *testing.T) {
	cfg := testConfig(t, "")
	stubPassword(t, "", nil)
	mustFail(t, cfg, "cannot be empty", "user", "add", "bob")
	mustRun(t, cfg, "Created user bob", "user", "add", "bob", "-p", "password1")
	stubPassword(t, "", errors.New("not a terminal"))
	mustFail(t, cfg, "reading password", "user", "passwd", "bob")
}

// fakeAMI answers one login with Success (or Error when ok is false) and
// returns its port.
func fakeAMI(t *testing.T, ok bool) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = conn.Write([]byte("Asterisk Call Manager/7.0.3\r\n"))
		r := bufio.NewReader(conn)
		for {
			line, err := r.ReadString('\n')
			if err != nil || line == "\r\n" {
				break
			}
		}
		resp := "Success"
		if !ok {
			resp = "Error"
		}
		_, _ = fmt.Fprintf(conn, "Response: %s\r\nActionID: test-1\r\nMessage: done\r\n\r\n", resp)
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func TestNodeCommands(t *testing.T) {
	cfg := testConfig(t, "")
	port := fakeAMI(t, true)

	mustRun(t, cfg, "Created node home (id=1, node#=2000)",
		"node", "add", "home", "-n", "2000", "-H", "127.0.0.1", "-p", fmt.Sprint(port), "-u", "admin", "-P", "pw")
	mustFail(t, cfg, "required flag", "node", "add", "nonum")

	out := mustRun(t, cfg, "AMI HOST", "node", "list")
	if !strings.Contains(out, "home") || !strings.Contains(out, "2000") {
		t.Errorf("node list:\n%s", out)
	}

	mustRun(t, cfg, "AMI connection to home", "node", "test", "1")

	mustRun(t, cfg, "Updated node hub (id=1)",
		"node", "edit", "1", "-N", "hub", "-n", "2001", "-H", "localhost", "-p", "5039", "-u", "u2", "-P", "p2")
	mustRun(t, cfg, "Node hub (id=1) disabled", "node", "disable", "1")
	mustRun(t, cfg, "Node hub (id=1) enabled", "node", "enable", "1")
	mustFail(t, cfg, "connection failed", "node", "test", "1")

	for _, sub := range []string{"edit", "enable", "disable", "delete", "test"} {
		mustFail(t, cfg, "invalid id", "node", sub, "x")
		mustFail(t, cfg, "not found", "node", sub, "99")
	}
	mustRun(t, cfg, "Deleted node hub (id=1)", "node", "delete", "1")
}

func TestBackupRestoreInspect(t *testing.T) {
	cfg := testConfig(t, "")
	mustRun(t, cfg, "Created user root", "user", "add", "root", "-P", "superuser", "-p", "password1")

	dir := t.TempDir()
	plain := filepath.Join(dir, "plain.owbackup")
	mustRun(t, cfg, "encrypted=false", "backup", "-o", plain)
	mustRun(t, cfg, "1 users", "inspect", plain)
	mustRun(t, cfg, "Restore complete", "restore", plain)

	enc := filepath.Join(dir, "enc.owbackup")
	mustRun(t, cfg, "encrypted=true", "backup", "-o", enc, "-p", "hunter2")
	mustRun(t, cfg, "Encrypted:      true", "inspect", enc)
	mustFail(t, cfg, "restore", "restore", enc)
	mustRun(t, cfg, "Restore complete", "restore", enc, "-p", "hunter2")

	// Without -o the backup goes in the current directory.
	t.Chdir(dir)
	mustRun(t, cfg, "Backup written to yaamon-", "backup")

	missing := filepath.Join(dir, "missing.owbackup")
	mustFail(t, cfg, "read backup", "restore", missing)
	mustFail(t, cfg, "read file", "inspect", missing)
	if err := os.WriteFile(missing, []byte("junk"), 0600); err != nil {
		t.Fatal(err)
	}
	mustFail(t, cfg, "", "inspect", missing)
	mustFail(t, cfg, "write", "backup", "-o", filepath.Join(dir, "no", "such", "dir", "x"))
}

func TestApply(t *testing.T) {
	cfg := testConfig(t, "")
	sf := filepath.Join(t.TempDir(), "state.yaml")
	if err := os.WriteFile(sf, []byte("users:\n  - username: root\n    permission: superuser\n    password: password1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	mustRun(t, cfg, "users: +1", "apply", "--dry-run", sf)
	mustRun(t, cfg, "users: +1", "apply", sf)
	mustRun(t, cfg, "No changes", "apply", sf)
	mustFail(t, cfg, "reading state file", "apply", sf+".missing")
}

func TestBadConfig(t *testing.T) {
	bad := filepath.Join(t.TempDir(), "missing.yaml")
	for _, args := range [][]string{
		{"serve"}, {"apply", "x"}, {"backup"}, {"restore", "x"},
		{"user", "list"}, {"node", "list"}, {"node", "test", "1"},
	} {
		mustFail(t, bad, "config", args...)
	}

	// A config whose database cannot be opened.
	cfg := testConfig(t, "")
	body, _ := os.ReadFile(cfg)
	noDB := strings.Replace(string(body), filepath.Dir(cfg), filepath.Join(filepath.Dir(cfg), "no", "such"), 1)
	if err := os.WriteFile(cfg, []byte(noDB), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"serve"}, {"backup"}, {"node", "test", "1"}} {
		mustFail(t, cfg, "database", args...)
	}
}

func TestServeRefusesPublicPlaintext(t *testing.T) {
	webFS = os.DirFS("../..")
	cfg := testConfig(t, "server:\n  bind_address: 8.8.8.8\n")
	mustFail(t, cfg, "plaintext HTTP on public address", "serve")
}

func TestExecuteExitsOnError(t *testing.T) {
	code := -1
	old := exit
	exit = func(c int) { code = c }
	t.Cleanup(func() { exit = old })

	resetFlags(rootCmd)
	rootCmd.SetOut(&bytes.Buffer{})
	rootCmd.SetErr(&bytes.Buffer{})
	rootCmd.SetArgs([]string{"no-such-command"})
	Execute(os.DirFS("../.."))
	if code != 1 {
		t.Errorf("exit code %d, want 1", code)
	}
}

func TestSetupLogging(t *testing.T) {
	for _, level := range []string{"debug", "info", "warn", "error", "bogus"} {
		setupLogging(level)
	}
	setupLogging("error")
}
