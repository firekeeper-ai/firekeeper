package sqlitejson

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/firekeeper-ai/firekeeper/internal/testenv"
)

// fixture creates a database with one table of mixed column types.
func fixture(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "with space.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, stmt := range []string{
		`CREATE TABLE threads (id TEXT, n INTEGER, ratio REAL, note TEXT, blobby BLOB)`,
		`INSERT INTO threads VALUES ('a', 1, 0.5, NULL, x'6869')`,
		`INSERT INTO threads VALUES ('b', 2, 1.5, 'two', NULL)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestRunInProcessMatchesSQLite3JSON(t *testing.T) {
	path := fixture(t)
	out, err := RunInProcess(context.Background(), "-readonly", "-json", path, "SELECT id, n, ratio, note, blobby FROM threads ORDER BY n")
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err := json.Unmarshal(out, &rows); err != nil {
		t.Fatalf("output is not a JSON array: %v\n%s", err, out)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rows))
	}
	if rows[0]["id"] != "a" || rows[0]["n"] != float64(1) || rows[0]["ratio"] != 0.5 || rows[0]["note"] != nil || rows[0]["blobby"] != "hi" {
		t.Errorf("first row = %v", rows[0])
	}
	if rows[1]["note"] != "two" || rows[1]["blobby"] != nil {
		t.Errorf("second row = %v", rows[1])
	}
	// Keys keep column order, which decoding into a map cannot show.
	if !strings.HasPrefix(string(out), `[{"id":"a","n":1,"ratio":0.5,"note":null,"blobby":"hi"}`) {
		t.Errorf("column order lost: %s", out)
	}
}

func TestRunInProcessNoRowsIsEmptyOutput(t *testing.T) {
	out, err := RunInProcess(context.Background(), "-readonly", "-json", fixture(t), "SELECT id FROM threads WHERE n > 99")
	if err != nil || len(out) != 0 {
		t.Fatalf("out = %q, err = %v; want no output and no error", out, err)
	}
}

func TestRunInProcessIsReadOnly(t *testing.T) {
	path := fixture(t)
	_, err := RunInProcess(context.Background(), "-readonly", "-json", path, "DELETE FROM threads")
	if err == nil {
		t.Fatal("a write succeeded through a read-only run")
	}
	out, err := RunInProcess(context.Background(), "-readonly", "-json", path, "SELECT COUNT(*) AS c FROM threads")
	if err != nil || !strings.Contains(string(out), `"c":2`) {
		t.Fatalf("rows were changed: %q, %v", out, err)
	}
}

func TestRunInProcessErrorsDoNotLeakQueryOrPath(t *testing.T) {
	path := fixture(t)
	_, err := RunInProcess(context.Background(), "-readonly", "-json", path, "SELECT secret_column FROM nowhere")
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, leak := range []string{"secret_column", "nowhere", filepath.Dir(path)} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("error %q leaks %q", err, leak)
		}
	}
	_, err = RunInProcess(context.Background(), "-readonly", "-json", filepath.Join(t.TempDir(), "missing.db"), "SELECT 1")
	if err == nil || strings.Contains(err.Error(), "missing.db") {
		t.Errorf("missing database error = %v", err)
	}
}

func TestRunInProcessErrorNamesResultCode(t *testing.T) {
	_, err := RunInProcess(context.Background(), "-readonly", "-json", fixture(t), "SELECT x FROM nowhere")
	if err == nil || !strings.Contains(err.Error(), "SQLITE_ERROR") {
		t.Errorf("error = %v, want result code SQLITE_ERROR", err)
	}
}

func TestRunInProcessRejectsOtherArguments(t *testing.T) {
	for _, args := range [][]string{
		nil,
		{"-json", "x.db", "SELECT 1"},
		{"-readonly", "-json", "x.db"},
		{"-readonly", "-csv", "x.db", "SELECT 1"},
		{"x.db", "SELECT 1", ".shell id"},
	} {
		if _, err := RunInProcess(context.Background(), args...); !errors.Is(err, ErrArguments) {
			t.Errorf("args %q: err = %v, want ErrArguments", args, err)
		}
	}
}

func TestRunFallsBackWithoutSQLite3(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	out, err := Run(context.Background(), "-readonly", "-json", fixture(t), "SELECT n FROM threads ORDER BY n")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"n":1`) || !strings.Contains(string(out), `"n":2`) {
		t.Fatalf("out = %s", out)
	}
}

func TestRunInProcessHonorsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := RunInProcess(ctx, "-readonly", "-json", fixture(t), "SELECT n FROM threads")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestReadOnlyDSNWindowsDrivePath(t *testing.T) {
	// filepath.Abs leaves a drive path alone only on Windows, so check the
	// slash handling directly.
	got := readOnlyDSN(`C:\Users\me\a b.db`)
	if filepath.Separator == '\\' && !strings.HasPrefix(got, "file:///C:/Users/me/a%20b.db?") {
		t.Errorf("dsn = %q", got)
	}
	if !strings.Contains(got, "mode=ro") {
		t.Errorf("dsn %q is not read-only", got)
	}
}

// A WAL database without its -shm file cannot be opened read-only from a
// directory that is not writable; Run must still read it.
func TestRunReadsWALDatabaseInReadOnlyDirectory(t *testing.T) {
	testenv.NeedTool(t, "sqlite3")
	if os.Getuid() == 0 || runtime.GOOS == "windows" {
		t.Skip("directory permissions do not apply")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "state.db")
	if out, err := exec.Command("sqlite3", path, "PRAGMA journal_mode=wal; CREATE TABLE x(a); INSERT INTO x VALUES (1);").CombinedOutput(); err != nil {
		t.Fatalf("create: %v: %s", err, out)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		os.Remove(path + suffix)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o755) })

	out, err := Run(context.Background(), "-readonly", "-json", path, "SELECT a FROM x")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(string(out), `"a":1`) {
		t.Fatalf("unexpected output %q", out)
	}
}

func TestTrailingCode(t *testing.T) {
	tests := []struct {
		stderr string
		code   int
		ok     bool
	}{
		{"Parse error in 4th command line argument: attempt to write a readonly database (8)\n", 8, true},
		{"Error: unable to open database file (14)", 14, true},
		{"  near \"SELEC\": syntax error (1)  \nsecond line (14)\n", 1, true},
		{"", 0, false},
		{"Error: unable to open database file", 0, false},
		{"first line\nsecond line (8)", 0, false},
		{"error (8) and more", 0, false},
		{"error ()", 0, false},
		{"error (-8)", 0, false},
		{"error (8a)", 0, false},
		{"error (123456789)", 0, false},
	}
	for _, tt := range tests {
		code, ok := trailingCode([]byte(tt.stderr))
		if code != tt.code || ok != tt.ok {
			t.Errorf("trailingCode(%q) = %d, %v; want %d, %v", tt.stderr, code, ok, tt.code, tt.ok)
		}
	}
}

func FuzzTrailingCode(f *testing.F) {
	f.Add([]byte("attempt to write a readonly database (8)"))
	f.Add([]byte("(14)\n(8)"))
	f.Add([]byte("()"))
	f.Fuzz(func(t *testing.T, stderr []byte) {
		code, ok := trailingCode(stderr)
		if !ok && code != 0 {
			t.Fatalf("code %d without ok", code)
		}
		if code < 0 || code > 9999 {
			t.Fatalf("code %d out of range", code)
		}
	})
}

// TestHelperProcess stands in for sqlite3 in the tests below: it writes
// SQLITEJSON_HELPER_STDERR to stderr and exits with SQLITEJSON_HELPER_EXIT.
func TestHelperProcess(t *testing.T) {
	exit := os.Getenv("SQLITEJSON_HELPER_EXIT")
	if exit == "" {
		return
	}
	os.Stderr.WriteString(os.Getenv("SQLITEJSON_HELPER_STDERR"))
	code := 1
	if exit != "1" {
		code = 8
	}
	os.Exit(code)
}

func helperError(t *testing.T, exit, stderr string) error {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
	cmd.Env = append(os.Environ(), "SQLITEJSON_HELPER_EXIT="+exit, "SQLITEJSON_HELPER_STDERR="+stderr)
	_, err := cmd.Output()
	if err == nil {
		t.Fatal("helper process succeeded")
	}
	return err
}

// sqlite3 3.53 exits with 1 and names the result code in its message;
// earlier versions exit with the code itself. Both mean the read-only WAL
// open failed.
func TestCantOpenWAL(t *testing.T) {
	tests := []struct {
		name, exit, stderr string
		want               bool
	}{
		{"code in message", "1", "Parse error in 4th command line argument: attempt to write a readonly database (8)\n", true},
		{"code as exit status", "8", "Error: attempt to write a readonly database\n", true},
		{"other error in message", "1", "Parse error: no such table: x (1)\n", false},
		{"exit 1 without code", "1", "Error: in prepare, no such table: x\n", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := cantOpenWAL(helperError(t, tt.exit, tt.stderr)); got != tt.want {
				t.Errorf("cantOpenWAL = %v, want %v", got, tt.want)
			}
		})
	}
	if cantOpenWAL(errors.New("not an exit error")) {
		t.Error("cantOpenWAL accepted an error that is not from sqlite3")
	}
}
