package sessionlog

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// FormatVersion is the on-disk session format. It is written as the first line
// of every file so a future migration chain can upgrade old logs in place.
const FormatVersion = 1

type storeHeader struct {
	Version int `json:"version"`
}

// Store persists a log as JSONL: one header line followed by one event per line.
// It is intentionally simple (no compression, no generations); the format
// version field is the extension point.
type Store struct {
	path string
}

// NewStore returns a store writing to path.
func NewStore(path string) *Store {
	return &Store{path: path}
}

// Path returns the backing file path.
func (s *Store) Path() string {
	return s.path
}

// Append writes one event. A missing or empty file is initialized with a
// header first.
func (s *Store) Append(ev Event) error {
	if ev.Seq < 0 {
		return fmt.Errorf("sessionlog: append event with negative seq")
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return fmt.Errorf("sessionlog: create dir: %w", err)
	}

	f, err := os.OpenFile(s.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("sessionlog: open %s: %w", s.path, err)
	}
	defer f.Close()

	if info, statErr := f.Stat(); statErr == nil && info.Size() == 0 {
		if err := writeLine(f, storeHeader{Version: FormatVersion}); err != nil {
			return err
		}
	}
	return writeLine(f, ev)
}

// Save atomically replaces the file with events: write to a sibling temp file,
// fsync, then rename. Readers never observe a partial log.
func (s *Store) Save(events []Event) error {
	if err := validate(events); err != nil {
		return err
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("sessionlog: create dir: %w", err)
	}

	tmp, err := os.CreateTemp(dir, ".session-*.jsonl")
	if err != nil {
		return fmt.Errorf("sessionlog: create temp: %w", err)
	}
	tmpName := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}()

	if err := writeLine(tmp, storeHeader{Version: FormatVersion}); err != nil {
		return err
	}
	for _, ev := range events {
		if err := writeLine(tmp, ev); err != nil {
			return err
		}
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("sessionlog: sync: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("sessionlog: close temp: %w", err)
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		return fmt.Errorf("sessionlog: rename: %w", err)
	}
	return nil
}

// Load reads and validates a log.
func (s *Store) Load() ([]Event, error) {
	f, err := os.Open(s.path)
	if err != nil {
		return nil, fmt.Errorf("sessionlog: open %s: %w", s.path, err)
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)

	if !sc.Scan() {
		if err := sc.Err(); err != nil {
			return nil, fmt.Errorf("sessionlog: read header: %w", err)
		}
		return nil, fmt.Errorf("sessionlog: %s is empty", s.path)
	}
	var hdr storeHeader
	if err := json.Unmarshal(sc.Bytes(), &hdr); err != nil {
		return nil, fmt.Errorf("sessionlog: decode header: %w", err)
	}
	if hdr.Version != FormatVersion {
		return nil, fmt.Errorf("sessionlog: unsupported format version %d (want %d)", hdr.Version, FormatVersion)
	}

	var events []Event
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var ev Event
		if err := json.Unmarshal(line, &ev); err != nil {
			return nil, fmt.Errorf("sessionlog: decode event %d: %w", len(events), err)
		}
		events = append(events, ev)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("sessionlog: read events: %w", err)
	}
	if err := validate(events); err != nil {
		return nil, err
	}
	return events, nil
}

func writeLine(w interface{ Write([]byte) (int, error) }, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("sessionlog: encode: %w", err)
	}
	if _, err := w.Write(append(raw, '\n')); err != nil {
		return fmt.Errorf("sessionlog: write: %w", err)
	}
	return nil
}
