package cpufreq

import (
	"os"
	"path/filepath"
)

// FS names are "/"-separated paths relative to /sys/devices/system/cpu.
type FS interface {
	ReadFile(name string) ([]byte, error)
	// WriteFile never creates files.
	WriteFile(name string, data []byte) error
	ReadDir(name string) ([]string, error)
}

func DirFS(root string) FS { return dirFS(root) }

type dirFS string

func (d dirFS) full(name string) string { return filepath.Join(string(d), filepath.FromSlash(name)) }

func (d dirFS) ReadFile(name string) ([]byte, error) { return os.ReadFile(d.full(name)) }

func (d dirFS) WriteFile(name string, data []byte) error {
	f, err := os.OpenFile(d.full(name), os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return err
	}
	_, werr := f.Write(data)
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	return cerr
}

func (d dirFS) ReadDir(name string) ([]string, error) {
	entries, err := os.ReadDir(d.full(name))
	if err != nil {
		return nil, err
	}
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Name()
	}
	return out, nil
}
