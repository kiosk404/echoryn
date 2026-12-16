package skills

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/kiosk404/echoryn/pkg/logger"
)

// Watcher monitors skill directories for changes and triggers reloads.
type Watcher struct {
	watcher  *fsnotify.Watcher
	registry *Registry
	dirs     []string
	debounce time.Duration
	stopCh   chan struct{}
	doneCh   chan struct{}
	mu       sync.Mutex
	running  bool
}

// NewWatcher creates a new file system watcher for skill directories.
func NewWatcher(registry *Registry, dirs []string) (*Watcher, error) {
	fsWatcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, fmt.Errorf("failed to create fsnotify watcher: %w", err)
	}

	w := &Watcher{
		watcher:  fsWatcher,
		registry: registry,
		dirs:     dirs,
		debounce: 100 * time.Millisecond,
		stopCh:   make(chan struct{}),
		doneCh:   make(chan struct{}),
	}

	return w, nil
}

// Start begins watching the configured directories.
// It runs in a background goroutine and returns immediately.
func (w *Watcher) Start(ctx context.Context) error {
	w.mu.Lock()
	if w.running {
		w.mu.Unlock()
		return fmt.Errorf("watcher already running")
	}
	w.running = true
	w.mu.Unlock()

	for _, dir := range w.dirs {
		expanded := expandPath(dir)
		if err := w.addDirRecursive(expanded); err != nil {
			logger.WarnX(logModule, "could not watch %s:%v", dir, err)
		}
	}

	go w.run(ctx)

	return nil
}

// Stop gracefully stops the watcher.
func (w *Watcher) Stop() error {
	w.mu.Lock()
	if !w.running {
		w.mu.Unlock()
		return nil
	}

	w.running = false
	w.mu.Unlock()

	close(w.stopCh)
	<-w.doneCh //  wait for goroutine to finish

	return nil
}

// --- internal ---

func (w *Watcher) addDirRecursive(dir string) error {
	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if err := w.watcher.Add(path); err != nil {
				return fmt.Errorf("failed to watch %s: %w", path, err)
			}
		}
		return nil
	})
}

// run consumes fsnotify events until the context is cancelled or Stop is
// called, debouncing bursts of SKILL.md writes into a single reload.
func (w *Watcher) run(ctx context.Context) {
	// timer is created lazily on the first relevant event and reset on every
	// following one. A nil timer means no reload is pending.
	var timer *time.Timer

	// Release resources on every exit path, including closed channels.
	defer func() {
		if timer != nil {
			timer.Stop()
		}
		_ = w.watcher.Close()
		close(w.doneCh)
	}()

	for {
		// A nil channel blocks forever, so the debounce case is only selected
		// while a reload is pending.
		var debounceC <-chan time.Time
		if timer != nil {
			debounceC = timer.C
		}

		select {
		case <-ctx.Done():
			return

		case <-w.stopCh:
			return

		case event, ok := <-w.watcher.Events:
			if !ok {
				return
			}
			if !w.handleEvent(event) {
				continue
			}
			if timer == nil {
				timer = time.NewTimer(w.debounce)
			} else {
				// Go 1.23+ timer semantics: Reset is safe without draining.
				timer.Reset(w.debounce)
			}

		case err, ok := <-w.watcher.Errors:
			if !ok {
				return
			}
			logger.ErrorX(logModule, "watcher error: %v", err)

		case <-debounceC:
			w.triggerReload(ctx)
			timer = nil
		}
	}
}

// handleEvent keeps the watch set in sync with the file system and reports
// whether the event should trigger a skill reload.
func (w *Watcher) handleEvent(event fsnotify.Event) bool {
	// Only SKILL.md changes affect the catalog.
	if filepath.Base(event.Name) == SkillFileName {
		return true
	}

	// Watch directories created after startup recursively, so a skill dropped
	// in as a whole tree (scripts/, references/, ...) is observed.
	if event.Has(fsnotify.Create) {
		if info, err := os.Stat(event.Name); err == nil && info.IsDir() {
			if err := w.addDirRecursive(event.Name); err != nil {
				logger.WarnX(logModule, "could not watch %s: %v", event.Name, err)
			}
			// Files copied into the new directory may predate the watch above,
			// so a SKILL.md inside it might not produce its own event.
			if _, err := os.Stat(filepath.Join(event.Name, SkillFileName)); err == nil {
				return true
			}
		}
	}

	return false
}

func (w *Watcher) triggerReload(ctx context.Context) {
	logger.InfoX(logModule, "skills changed, reloading...")
	if err := w.registry.Reload(ctx); err != nil {
		logger.ErrorX(logModule, "failed to reload skills: %v", err)
	} else {
		logger.InfoX(logModule, "reloaded %d skill(s)", w.registry.Count())
	}
}
