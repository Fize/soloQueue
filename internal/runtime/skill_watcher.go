package runtime

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/xiaobaitu/soloqueue/internal/agenttools/skill"
	"github.com/xiaobaitu/soloqueue/internal/infra/logger"
)

const skillHotReloadDebounce = 250 * time.Millisecond

// skillLinkPollInterval is how often symlinked skill directories are checked
// for removal or retargeting. kqueue (macOS/BSD) reports no event when a link
// is deleted, because its entry watch follows the link to the target.
const skillLinkPollInterval = 2 * time.Second

// skillWatcher watches each directory discovered under an installed-skills
// root. ClawHub creates directories before extracting SKILL.md, so newly
// discoverable directories are added before the debounced rebuild runs.
type skillWatcher struct {
	registry *skill.SkillRegistry
	dirs     map[string]string
	log      *logger.Logger
	watcher  *fsnotify.Watcher

	closed         chan struct{}
	closeOnce      sync.Once
	done           chan struct{}
	rebuildRequest chan struct{}
	rebuildFn      func() error
	// watchedDirs maps each discovered directory (as spelled under its skills
	// root, possibly through symlinks) to the resolved path actually watched.
	// Watching the resolved path matters on kqueue: a symlink already seen as a
	// directory entry is registered as the link itself and never followed.
	watchedDirs map[string]string
	// linkDirs is the subset of watchedDirs whose own path is a symlink.
	linkDirs map[string]struct{}
}

// registerSkillHotReload starts watching installed Skill directories and
// returns an idempotent close function for runtime shutdown.
func registerSkillHotReload(reg *skill.SkillRegistry, dirs map[string]string, log *logger.Logger) func() {
	if reg == nil {
		return func() {}
	}

	sw, err := newSkillWatcher(reg, dirs, log)
	if err != nil {
		log.Warn(logger.CatApp, "skills hot-reload: cannot create watcher", "err", err.Error())
		return func() {}
	}
	go sw.run()
	return sw.Close
}

func newSkillWatcher(reg *skill.SkillRegistry, dirs map[string]string, log *logger.Logger) (*skillWatcher, error) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}

	sw := &skillWatcher{
		registry:       reg,
		dirs:           cloneSkillDirs(dirs),
		log:            log,
		watcher:        watcher,
		closed:         make(chan struct{}),
		done:           make(chan struct{}),
		rebuildRequest: make(chan struct{}, 1),
		watchedDirs:    make(map[string]string),
		linkDirs:       make(map[string]struct{}),
	}
	sw.rebuildFn = func() error { return sw.registry.Rebuild(sw.dirs) }

	for _, dir := range sw.dirs {
		if dir == "" {
			continue
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			_ = watcher.Close()
			log.Warn(logger.CatApp, "skills hot-reload: cannot create skills dir", "path", dir, "err", err.Error())
			return nil, err
		}
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			_ = watcher.Close()
			if err == nil {
				err = fmt.Errorf("skills path is not a directory")
			}
			return nil, fmt.Errorf("invalid skills directory %s: %w", dir, err)
		}
		if err := sw.refreshSkillWatches(dir); err != nil {
			_ = watcher.Close()
			log.Warn(logger.CatApp, "skills hot-reload: cannot enumerate skills dirs", "path", dir, "err", err.Error())
			return nil, err
		}
	}
	return sw, nil
}

func cloneSkillDirs(dirs map[string]string) map[string]string {
	cloned := make(map[string]string, len(dirs))
	for scope, dir := range dirs {
		cloned[scope] = dir
	}
	return cloned
}

func (sw *skillWatcher) refreshSkillWatches(root string) error {
	discovered, err := skill.DiscoverSkillDirectories(root)
	if err != nil {
		return err
	}
	desired := make(map[string]struct{}, len(discovered))
	for _, path := range discovered {
		path = filepath.Clean(path)
		desired[path] = struct{}{}
		real := path
		if resolved, err := filepath.EvalSymlinks(path); err == nil {
			real = resolved
		}
		old, watched := sw.watchedDirs[path]
		if watched && old == real {
			continue
		}
		if !sw.isWatchingReal(real) {
			if err := sw.watcher.Add(real); err != nil {
				return fmt.Errorf("watch skill dir %s: %w", path, err)
			}
		}
		sw.watchedDirs[path] = real
		if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
			sw.linkDirs[path] = struct{}{}
		} else {
			delete(sw.linkDirs, path)
		}
		if watched {
			sw.releaseReal(old)
		}
	}
	root = filepath.Clean(root)
	for path, real := range sw.watchedDirs {
		if !pathWithin(root, path) {
			continue
		}
		if _, keep := desired[path]; keep {
			continue
		}
		delete(sw.watchedDirs, path)
		delete(sw.linkDirs, path)
		sw.releaseReal(real)
	}
	return nil
}

// checkLinkDirs refreshes the roots of symlinked directories that no longer
// resolve to the path being watched.
func (sw *skillWatcher) checkLinkDirs() {
	stale := make(map[string]struct{})
	for path := range sw.linkDirs {
		real, err := filepath.EvalSymlinks(path)
		if err == nil && real == sw.watchedDirs[path] {
			continue
		}
		if root, ok := sw.configuredRootFor(path); ok {
			stale[root] = struct{}{}
		}
	}
	for root := range stale {
		if err := sw.refreshSkillWatches(root); err != nil {
			sw.log.Warn(logger.CatApp, "skills hot-reload: refresh watches failed", "path", root, "err", err.Error())
		}
	}
	if len(stale) > 0 {
		sw.scheduleRebuild()
	}
}

func (sw *skillWatcher) isWatchingReal(real string) bool {
	for _, r := range sw.watchedDirs {
		if r == real {
			return true
		}
	}
	return false
}

// releaseReal stops watching a resolved directory once no discovered path
// refers to it any more.
func (sw *skillWatcher) releaseReal(real string) {
	if !sw.isWatchingReal(real) {
		_ = sw.watcher.Remove(real)
	}
}

// displayPath translates an event reported under a resolved watch path back to
// the discovered spelling under a skills root. Paths that already sit under a
// root, or that no watch covers, are returned unchanged.
func (sw *skillWatcher) displayPath(path string) string {
	path = filepath.Clean(path)
	if _, ok := sw.configuredRootFor(path); ok {
		return path
	}
	bestReal, bestPath := "", ""
	for discovered, real := range sw.watchedDirs {
		if pathWithin(real, path) && len(real) > len(bestReal) {
			bestReal, bestPath = real, discovered
		}
	}
	if bestReal == "" {
		return path
	}
	rel, _ := filepath.Rel(bestReal, path)
	return filepath.Join(bestPath, rel)
}

func pathWithin(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (sw *skillWatcher) run() {
	defer close(sw.done)
	defer func() {
		if r := recover(); r != nil {
			sw.log.Error(logger.CatApp, "skills hot-reload goroutine panic recovered", "panic", fmt.Sprintf("%v", r))
		}
	}()

	var timer *time.Timer
	var timerCh <-chan time.Time
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	linkPoll := time.NewTicker(skillLinkPollInterval)
	defer linkPoll.Stop()

	for {
		select {
		case <-sw.closed:
			return
		case evt, ok := <-sw.watcher.Events:
			if !ok {
				return
			}
			sw.handleEvent(evt)
		case err, ok := <-sw.watcher.Errors:
			if !ok {
				return
			}
			sw.log.Warn(logger.CatApp, "skills hot-reload watch error", "err", err.Error())
		case <-sw.rebuildRequest:
			if timer == nil {
				timer = time.NewTimer(skillHotReloadDebounce)
			} else {
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(skillHotReloadDebounce)
			}
			timerCh = timer.C
		case <-linkPoll.C:
			sw.checkLinkDirs()
		case <-timerCh:
			timerCh = nil
			if err := sw.rebuildFn(); err != nil {
				sw.log.Warn(logger.CatApp, "skills hot-reload: rebuild failed", "err", err.Error())
				continue
			}
			sw.log.Info(logger.CatApp, "skills hot-reload completed")
		}
	}
}

func (sw *skillWatcher) handleEvent(evt fsnotify.Event) {
	if !evt.Has(fsnotify.Write) && !evt.Has(fsnotify.Create) && !evt.Has(fsnotify.Rename) && !evt.Has(fsnotify.Remove) {
		return
	}

	evt.Name = sw.displayPath(evt.Name)
	if root, ok := sw.skillRootFor(evt.Name); ok {
		directoryChange := sw.isDirectoryChange(evt)
		entrypointChange := isSkillEntrypoint(filepath.Base(evt.Name))
		if directoryChange || entrypointChange {
			if err := sw.refreshSkillWatches(root); err != nil {
				sw.log.Warn(logger.CatApp, "skills hot-reload: refresh watches failed", "path", root, "err", err.Error())
			}
		}
		if entrypointChange || directoryChange {
			sw.scheduleRebuild()
		}
	}
}

func (sw *skillWatcher) isDirectoryChange(evt fsnotify.Event) bool {
	if evt.Has(fsnotify.Create) {
		// Stat follows symlinks so a newly linked skill directory is watched.
		info, err := os.Stat(evt.Name)
		return err == nil && info.IsDir()
	}
	if evt.Has(fsnotify.Remove) || evt.Has(fsnotify.Rename) {
		_, watched := sw.watchedDirs[filepath.Clean(evt.Name)]
		return watched
	}
	return false
}

func (sw *skillWatcher) skillRootFor(path string) (string, bool) {
	return sw.configuredRootFor(sw.displayPath(path))
}

func (sw *skillWatcher) configuredRootFor(path string) (string, bool) {
	path = filepath.Clean(path)
	best := ""
	for _, root := range sw.dirs {
		root = filepath.Clean(root)
		if pathWithin(root, path) && len(root) > len(best) {
			best = root
		}
	}
	return best, best != ""
}

func isSkillEntrypoint(name string) bool {
	switch name {
	case "SKILL.md", "skill.md", "skills.md":
		return true
	default:
		return false
	}
}

func (sw *skillWatcher) scheduleRebuild() {
	select {
	case <-sw.closed:
		return
	default:
	}
	select {
	case sw.rebuildRequest <- struct{}{}:
	default:
	}
}

// Close stops event delivery, cancels pending rebuilds, and waits for the
// watcher goroutine so Stack.Shutdown cannot leave a background listener.
func (sw *skillWatcher) Close() {
	sw.closeOnce.Do(func() {
		close(sw.closed)
		if err := sw.watcher.Close(); err != nil {
			sw.log.Warn(logger.CatApp, "skills hot-reload: failed to close watcher", "err", err.Error())
		}
		<-sw.done
	})
}
