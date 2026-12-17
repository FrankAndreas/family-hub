package wall

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/frankandreas/family-hub/go/pictures"

	"github.com/frankandreas/family-hub/backend/internal/neterr"
)

const (
	rescan = 10 * time.Minute
	// cacheLimit is how much the scaled photos may take on the disk, in bytes.
	cacheLimit = 500 << 20
)

var (
	// suffixes are the photos' file names' ends, in lower case.
	suffixes = []string{".jpg", ".jpeg", ".png", ".webp", ".heic", ".heif"}
	// skippedFolders are Synology's thumbnails, recycle bin and snapshots.
	skippedFolders = []string{"@eaDir", "#recycle", "#snapshot"}
	// onTheScreen is a photo as the wall shows it. A picture of more pixels is refused from its header, before any is
	// decoded, like an unreadable one: some formats (an interlaced PNG, a progressive JPEG, HEIC) are decoded whole,
	// about 3.5 bytes a pixel, so a 0.4 MB file of 144 megapixels took the hub to 500 MB. 64 megapixels (about
	// 250 MB at most, one photo at a time) leave room above phones (48) and most cameras (61).
	onTheScreen = pictures.FitOptions{
		Formats:   []pictures.Format{pictures.JPEG, pictures.PNG, pictures.WebP, pictures.HEIC},
		MaxPixels: 64_000_000, Width: 1920, Height: 1440, Quality: 80,
	}
)

// Photos is the wall's photo frame: the photos of a folder and all its subfolders, scaled to the screen's size without
// their metadata (place, camera), from a cache in the data folder. The wall knows a photo only by an id that tells
// nothing; no path ever comes from a request.
type Photos struct {
	// Fit scales the photo at a path; tests replace it.
	Fit func(ctx context.Context, path string) ([]byte, error)
	// Clock is for the age of the last scan; tests replace it.
	Clock func() time.Time

	folder, cache string

	// scanning is held by the one request that walks the folder, scaling by the one that scales a photo: the NAS has
	// little memory and a small CPU. Both are apart from mu, so whoever needs neither doesn't wait.
	scanning, scaling chan struct{}

	mu sync.Mutex // guards the fields below
	// found is what the last scan found: the photos' paths in the folder by their ids. It is never changed, only replaced.
	found   map[string]string
	scanned time.Time
	// failed are the photos that can't be read, by their cache key: a replaced file has a new one and is tried again.
	// Package pictures says that of every file it can't open or read, also of one this process has no right to: giving the
	// right back changes no key, so such a photo stays hidden until a restart, as in Python.
	failed map[string]bool
	// troubled are the photos whose scaling failed for any other reason (writing the result, say), by their cache key: each is logged once until it
	// succeeds, and tried again at every request.
	troubled map[string]bool
	// cacheBroken: the cache takes no files, which is logged once until it does again.
	cacheBroken bool
}

// NewPhotos shows the photos in photoDir (PHOTO_DIR; "" is none) and keeps the scaled ones in dataDir.
func NewPhotos(photoDir, dataDir string) *Photos {
	if photoDir != "" {
		photoDir = filepath.Clean(photoDir)
	}
	return &Photos{
		Fit: func(ctx context.Context, path string) ([]byte, error) { return pictures.Fit(ctx, path, onTheScreen) },

		Clock: time.Now, folder: photoDir, cache: filepath.Join(dataDir, "photo-cache"),
		scanning: make(chan struct{}, 1), scaling: make(chan struct{}, 1),
		failed: map[string]bool{}, troubled: map[string]bool{},
	}
}

// IDs are the photos' ids in random order; false without a photo folder, or when the request ended first.
func (p *Photos) IDs(ctx context.Context) ([]string, bool) {
	found, ok := p.photos(ctx)
	if !ok {
		return nil, false
	}
	ids := make([]string, 0, len(found))
	for id := range found {
		ids = append(ids, id)
	}
	rand.Shuffle(len(ids), func(i, j int) { ids[i], ids[j] = ids[j], ids[i] })
	return ids, true
}

// Scaled is the path of the scaled photo, made the first time. False if there is no such photo, it can't be read, or the
// request ended before its turn.
func (p *Photos) Scaled(ctx context.Context, id string) (path string, ok bool) {
	found, _ := p.photos(ctx)
	relative, known := found[id]
	if !known {
		return "", false
	}
	source := filepath.Join(p.folder, relative)
	info, err := os.Stat(source)
	// Opening a pipe would wait for ever
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	// The Python backend's names, so that its cache is used on
	key := hash(fmt.Sprintf("%s|%d|%d", relative, info.Size(), info.ModTime().UnixNano()))
	target := filepath.Join(p.cache, key+".jpg")
	if inCache(target) {
		return target, true
	}
	if p.isBad(key) {
		return "", false
	}
	if !take(ctx, p.scaling) {
		return "", false
	}
	defer give(p.scaling)
	// Another request may have scaled it, or found it bad, while this one waited
	if inCache(target) {
		return target, true
	}
	if p.isBad(key) {
		return "", false
	}
	if !p.scale(ctx, source, target, key, relative) {
		return "", false
	}
	prune(p.cache, cacheLimit)
	return target, true
}

// scale puts the scaled photo into the cache, and tells whether it is there.
func (p *Photos) scale(ctx context.Context, source, target, key, relative string) bool {
	// The file comes first: a cache that takes none costs no decoding
	partial, err := create(target + ".tmp")
	if err != nil {
		p.cacheFails(err)
		return false
	}
	defer os.Remove(partial.Name()) // of a failed write; a finished one has its new name
	defer partial.Close()           // likewise
	content, err := p.Fit(ctx, source)
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return false // the request's end, not the photo's fault
	case errors.Is(err, fs.ErrNotExist):
		return false // moved away just now
	case err != nil:
		if p.firstTrouble(key, errors.Is(err, pictures.ErrUnreadable)) {
			slog.Warn("Photo can't be shown", "photo", relative, "error", kind(err))
		}
		return false
	}
	if err := finish(partial, content, target); err != nil {
		p.cacheFails(err)
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cacheBroken = false
	delete(p.troubled, key)
	return true
}

// firstTrouble notes that the photo wasn't scaled, for good if it is a bad one, and tells whether that is news.
func (p *Photos) firstTrouble(key string, bad bool) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if bad {
		p.failed[key] = true
		delete(p.troubled, key)
		return true
	}
	known := p.troubled[key]
	p.troubled[key] = true
	return !known
}

// create makes the file, and its folder if needed. One left behind when the hub was killed is used again.
func create(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	return os.Create(path)
}

// finish writes the file and gives it its name once it is whole, also if the power fails.
func finish(partial *os.File, content []byte, target string) error {
	if _, err := partial.Write(content); err != nil {
		return err
	}
	if err := partial.Sync(); err != nil {
		return err
	}
	if err := partial.Close(); err != nil {
		return err
	}
	return os.Rename(partial.Name(), target)
}

func (p *Photos) isBad(key string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.failed[key]
}

// cacheFails logs that the cache takes no files (a full or read-only disk). The photo is tried again the next time.
func (p *Photos) cacheFails(err error) {
	p.mu.Lock()
	known := p.cacheBroken
	p.cacheBroken = true
	p.mu.Unlock()
	if !known {
		slog.Warn("Scaled photos can't be kept in the data folder, so new ones aren't shown", "error", kind(err))
	}
}

// inCache tells whether the scaled photo is there, and notes that it was served: the cache drops those served long ago
// first (by the time of the last change, as many NAS volumes don't keep that of the last access).
func inCache(target string) bool {
	if _, err := os.Stat(target); err != nil {
		return false
	}
	now := time.Now()
	_ = os.Chtimes(target, now, now) // on a read-only disk it is still shown
	return true
}

// prune removes the photos served longest ago until the cache has at most limit bytes, and unfinished files (*.tmp) that a
// killed hub left, Go's or Python's. It runs while its caller holds the scaling slot, so none of them is being written.
func prune(cache string, limit int64) {
	entries, err := os.ReadDir(cache)
	if err != nil {
		return
	}
	var files []fs.FileInfo
	var total int64
	for _, entry := range entries {
		switch filepath.Ext(entry.Name()) {
		case ".tmp":
			_ = os.Remove(filepath.Join(cache, entry.Name()))
			continue
		case ".jpg":
		default:
			continue
		}
		if info, err := entry.Info(); err == nil {
			files = append(files, info)
			total += info.Size()
		}
	}
	slices.SortFunc(files, func(a, b fs.FileInfo) int {
		return cmp.Or(a.ModTime().Compare(b.ModTime()), cmp.Compare(a.Size(), b.Size()), strings.Compare(a.Name(), b.Name()))
	})
	for _, file := range files {
		if total <= limit {
			return
		}
		if err := os.Remove(filepath.Join(cache, file.Name())); err == nil {
			total -= file.Size()
		}
	}
}

// photos are the photos' paths in the folder by their ids, scanned at most every 10 minutes. False without a folder, or
// when the request ended before another one's scan did.
func (p *Photos) photos(ctx context.Context) (map[string]string, bool) {
	if p.folder == "" {
		return nil, false
	}
	if found, ok := p.lastScan(); ok {
		return found, true
	}
	if !take(ctx, p.scanning) {
		return nil, false
	}
	defer give(p.scanning)
	if found, ok := p.lastScan(); ok {
		return found, true
	}
	started := p.Clock()
	found := map[string]string{}
	if err := p.walk("", found); err != nil {
		slog.Warn("The photo folder can't be read", "error", kind(err))
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.found, p.scanned = found, started
	return found, true
}

// lastScan is what the last scan found, if it still counts.
func (p *Photos) lastScan() (map[string]string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.found, p.found != nil && p.Clock().Sub(p.scanned) < rescan
}

// walk adds the photos in this folder of the photo folder ("" is itself) and its subfolders to found. A link to a folder
// isn't followed; one to a file counts as the file. A subfolder that can't be read is logged and left out.
func (p *Photos) walk(folder string, found map[string]string) error {
	entries, err := os.ReadDir(filepath.Join(p.folder, folder))
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		relative := filepath.Join(folder, name)
		if entry.IsDir() {
			if slices.Contains(skippedFolders, name) {
				continue
			}
			if err := p.walk(relative, found); err != nil {
				slog.Warn("A folder of photos can't be read", "folder", relative, "error", kind(err))
			}
			continue
		}
		if !slices.Contains(suffixes, strings.ToLower(filepath.Ext(name))) {
			continue
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			if info, err := os.Stat(filepath.Join(p.folder, relative)); err == nil && info.IsDir() {
				continue
			}
		}
		found[hash(relative)[:16]] = relative
	}
	return nil
}

// hash is the SHA-256 of the text's bytes: a file name need not be UTF-8.
func hash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// take waits for the turn that place stands for; false when the request ends first.
func take(ctx context.Context, place chan struct{}) bool {
	select {
	case place <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func give(place chan struct{}) { <-place }

// kind is an error for the log, without a path: what the system says ("permission denied"), that it is no picture, or
// the kind of any other.
func kind(err error) string {
	var system syscall.Errno
	switch {
	case errors.As(err, &system):
		return system.Error()
	case errors.Is(err, pictures.ErrUnreadable):
		return pictures.ErrUnreadable.Error()
	}
	return neterr.Kind(err)
}
