package cloudsync

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// MakeCacheDir creates dir, readable by the user only except on Windows,
// where it inherits its parent's permissions. Transcripts in it are not
// redacted.
func MakeCacheDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return errors.New("create cache directory")
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(dir, 0o700); err != nil {
			return errors.New("protect cache directory")
		}
	}
	return nil
}

// ReadCapped reads at most limit bytes of path. It accepts any file mode:
// agents write their login files as 0600, but a looser mode is the user's
// choice and does not stop the import.
func ReadCapped(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("file too large")
	}
	return data, nil
}

// SafeID reports whether id is safe to use as a file name and header value:
// 1 to 128 ASCII letters, digits, '-' or '_', excluding Windows device names.
func SafeID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for _, c := range id {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_':
		default:
			return false
		}
	}
	upper := strings.ToUpper(id)
	switch upper {
	case "CON", "PRN", "AUX", "NUL":
		return false
	}
	if len(upper) == 4 && (strings.HasPrefix(upper, "COM") || strings.HasPrefix(upper, "LPT")) &&
		upper[3] >= '0' && upper[3] <= '9' {
		return false
	}
	return true
}

// WriteAtomic replaces path with data through a rename, mode 0600, so a crash
// never leaves a torn file. A nonzero mtime becomes the file's time.
func WriteAtomic(path string, data []byte, mtime time.Time) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return errors.New("write cache file")
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := os.Chmod(name, 0o600); err != nil {
		tmp.Close()
		return errors.New("write cache file")
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return errors.New("write cache file")
	}
	if err := tmp.Close(); err != nil {
		return errors.New("write cache file")
	}
	if !mtime.IsZero() {
		_ = os.Chtimes(name, mtime, mtime)
	}
	if err := os.Rename(name, path); err != nil {
		return errors.New("write cache file")
	}
	return nil
}
