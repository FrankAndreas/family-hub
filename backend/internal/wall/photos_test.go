package wall_test

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/frankandreas/family-hub/go/pictures"

	"github.com/frankandreas/family-hub/backend/internal/apitest"
	"github.com/frankandreas/family-hub/backend/internal/wall"
)

// The wall's photo frame: photos from a read-only folder and its subfolders, scaled, metadata dropped.

// frame is a hub with a photo folder.
type frame struct {
	*apitest.World
	t      *testing.T
	folder string
	// opened are the photos decoded so far.
	opened []string
}

func newFrame(t *testing.T) *frame {
	t.Helper()
	f := &frame{t: t, folder: t.TempDir()}
	f.World = apitest.New(t, map[string]string{"PHOTO_DIR": f.folder})
	fit := f.Photos.Fit
	f.Photos.Fit = func(ctx context.Context, path string) ([]byte, error) {
		f.opened = append(f.opened, filepath.Base(path))
		return fit(ctx, path)
	}
	return f
}

// file puts a file with this content into the folder.
func (f *frame) file(name string, content []byte) string {
	f.t.Helper()
	path := filepath.Join(f.folder, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		f.t.Fatal(err)
	}
	return path
}

// photo puts a photo of 400 × 300 into the folder.
func (f *frame) photo(name string) string {
	f.t.Helper()
	return f.file(name, red(f.t, 400, 300, strings.EqualFold(filepath.Ext(name), ".png")))
}

func (f *frame) sample(name string) string {
	f.t.Helper()
	return f.file(name, sample(f.t, name))
}

func (f *frame) ids() []string {
	f.t.Helper()
	got := f.Get("/api/wall/photos")
	got.Want(200, "")
	var found struct{ IDs []string }
	got.Decode(&found)
	return found.IDs
}

// onlyID is the id of the folder's one photo.
func (f *frame) onlyID() string {
	f.t.Helper()
	ids := f.ids()
	if len(ids) != 1 {
		f.t.Fatalf("%d photos, want 1", len(ids))
	}
	return ids[0]
}

func (f *frame) show(id string) *apitest.Response { return f.Get("/api/wall/photos/" + id) }

// cached are the names in the photo cache.
func (f *frame) cached() (names []string) {
	entries, _ := os.ReadDir(f.cacheDir())
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func (f *frame) cacheDir() string { return filepath.Join(f.Settings.DataDir, "photo-cache") }

func red(t *testing.T, width, height int, asPNG bool) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for i := range width * height {
		img.Set(i%width, i/width, color.RGBA{R: 200, G: uint8(i), A: 255})
	}
	var out bytes.Buffer
	var err error
	if asPNG {
		err = png.Encode(&out, img)
	} else {
		err = jpeg.Encode(&out, img, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func sample(t *testing.T, name string) []byte {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return content
}

// size is the size of the JPEG an answer holds.
func size(t *testing.T, got *apitest.Response) image.Point {
	t.Helper()
	got.Want(200, "")
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(got.Body))
	if err != nil {
		t.Fatalf("no JPEG: %v", err)
	}
	return image.Pt(cfg.Width, cfg.Height)
}

func TestScanRecursiveAndSkips(t *testing.T) {
	f := newFrame(t)
	for _, name := range []string{"a.jpg", "sub/b.PNG", "sub/deeper/c.jpeg", "@eaDir/x.jpg", "sub/@eaDir/x.jpg",
		"#recycle/y.jpg", "#snapshot/z.jpg", ".hidden.jpg", ".hidden/h.jpg", "x.jpg/d.WebP", "e.heic", "f.Heif"} {
		f.photo(name)
	}
	f.file("clip.mov", []byte("movie"))
	f.file("jpg", nil)
	f.file("g.jpg.txt", nil)
	if got := f.ids(); len(got) != 6 {
		t.Errorf("%d photos, want 6", len(got))
	}
}

func TestIDsHidePaths(t *testing.T) {
	f := newFrame(t)
	f.photo("Ferien 2026/strand.jpg")
	body := string(f.Get("/api/wall/photos").Body)
	if strings.Contains(body, "strand") || strings.Contains(body, "Ferien") || strings.Contains(body, "/") {
		t.Errorf("%s", body)
	}
}

func TestIDsInRandomOrder(t *testing.T) {
	f := newFrame(t)
	for i := range 30 {
		f.file(fmt.Sprintf("%d.jpg", i), nil)
	}
	first, second := f.ids(), f.ids()
	if slices.Equal(first, second) {
		t.Error("twice the same order")
	}
	slices.Sort(first)
	slices.Sort(second)
	if len(first) != 30 || !slices.Equal(first, second) {
		t.Errorf("%d and %d photos, want the same 30", len(first), len(second))
	}
}

func TestAnEmptyFolderIsAnEmptyList(t *testing.T) {
	if got := strings.TrimSpace(string(newFrame(t).Get("/api/wall/photos").Body)); got != `{"ids":[]}` {
		t.Errorf("%s", got)
	}
}

func TestScaledFitsAndDropsExif(t *testing.T) {
	f := newFrame(t)
	// 3000 × 1000 with the orientation 6 and a place
	f.sample("jpeg_3000x1000_orientation6_gps.jpg")
	got := f.show(f.onlyID())
	if s := size(t, got); s.Y != 1440 || s.X < 479 || s.X > 481 {
		t.Errorf("%v, want 480 × 1440", s)
	}
	if bytes.Contains(got.Body, []byte("Exif")) {
		t.Error("the answer has Exif")
	}
	for name, want := range map[string]string{
		"Content-Type": "image/jpeg", "Cache-Control": "public, max-age=86400", "Content-Length": fmt.Sprint(len(got.Body)),
	} {
		if got.Header.Get(name) != want {
			t.Errorf("%s: %q, want %q", name, got.Header.Get(name), want)
		}
	}
}

func TestSmallPhotoNotEnlarged(t *testing.T) {
	f := newFrame(t)
	f.file("small.png", red(t, 200, 100, true))
	if got := size(t, f.show(f.onlyID())); got != image.Pt(200, 100) {
		t.Errorf("%v, want 200 × 100", got)
	}
}

func TestAnIPhonePhoto(t *testing.T) {
	f := newFrame(t)
	f.file("IMG_1.HEIC", sample(t, "heic.heic"))
	size(t, f.show(f.onlyID()))
}

func TestCacheReused(t *testing.T) {
	f := newFrame(t)
	f.photo("a.jpg")
	id := f.onlyID()
	first, again := f.show(id), f.show(id)
	again.Want(200, "")
	if len(f.opened) != 1 || !bytes.Equal(first.Body, again.Body) {
		t.Errorf("decoded %d times, want once and the same answer", len(f.opened))
	}
	if names := f.cached(); len(names) != 1 || !strings.HasSuffix(names[0], ".jpg") {
		t.Errorf("in the cache: %q, want the one photo", names)
	}
}

// Photos the Python backend scaled are served as they are. Its ids and keys for this file, worked out with Python.
func TestPythonsCacheIsUsed(t *testing.T) {
	f := newFrame(t)
	path := f.file("Ferien 2026/Zürich.jpg", []byte("not a photo"))
	modified := time.Unix(0, 1764662400123456789)
	if err := os.Chtimes(path, modified, modified); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(f.cacheDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	cached := filepath.Join(f.cacheDir(), "1f2a52dba9c33f283d4605afdcc9c620b109beb3c05d692a3daffaec2cb757e7.jpg")
	if err := os.WriteFile(cached, []byte("as Python scaled it"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(cached, modified, modified); err != nil {
		t.Fatal(err)
	}
	if id := f.onlyID(); id != "f3a76ecd916cb6ca" {
		t.Errorf("id %s, want Python's", id)
	}
	if got := f.show("f3a76ecd916cb6ca"); got.Status != 200 || string(got.Body) != "as Python scaled it" {
		t.Errorf("%d %s", got.Status, got.Body)
	}
	if len(f.opened) != 0 {
		t.Errorf("decoded %q", f.opened)
	}
	// Serving touches it: those served long ago are the first to go
	if info, err := os.Stat(cached); err != nil || time.Since(info.ModTime()) > time.Minute {
		t.Errorf("the cached file wasn't touched: %v", err)
	}
}

func TestUnknownID404(t *testing.T) {
	f := newFrame(t)
	f.photo("a.jpg")
	for _, id := range []string{"0123456789abcdef", "..%2F..%2Fetc%2Fpasswd", "a.jpg", "%00"} {
		f.show(id).Want(404, "photo_not_found")
	}
}

func TestUnreadablePhotoIs404(t *testing.T) {
	f := newFrame(t)
	f.file("broken.jpg", []byte("not a photo"))
	gone := f.photo("gone.jpg")
	ids := f.ids()
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 {
		t.Fatalf("%d photos, want 2", len(ids))
	}
	for _, id := range ids {
		f.show(id).Want(404, "photo_not_found")
	}
	if names := f.cached(); len(names) != 0 {
		t.Errorf("left in the cache: %q", names)
	}
}

// A small file can hold a giant picture: an interlaced PNG is decoded whole, so one of 144 megapixels took the hub to
// 500 MB. Its header alone tells its size, and one above the limit is refused before any pixel is decoded, like an
// unreadable photo.
func TestAGiantPictureIsRefusedFromItsHeader(t *testing.T) {
	f := newFrame(t)
	f.file("sub/giant.png", interlacedPNG(t, 8200, 8000)) // 65.6 megapixels in 0.2 MB
	id := f.onlyID()
	f.show(id).Want(404, "photo_not_found")
	f.show(id).Want(404, "photo_not_found")
	if len(f.opened) != 1 {
		t.Errorf("opened %d times, want once", len(f.opened))
	}
	if logged := f.Logs(); strings.Count(logged, "can't be shown") != 1 || !strings.Contains(logged, "sub/giant.png") {
		t.Errorf("logged %q, want the photo once", logged)
	}
}

// The limit itself is still shown: 64,000,000 pixels exactly.
func TestAPictureAtTheLimitIsShown(t *testing.T) {
	f := newFrame(t)
	f.file("limit.png", interlacedPNG(t, 8000, 8000))
	if got := size(t, f.show(f.onlyID())); got != image.Pt(1440, 1440) {
		t.Errorf("shown at %v, want 1440 × 1440", got)
	}
}

// interlacedPNG is a black, Adam7-interlaced RGB PNG of this size: its zeros pack into a small file.
func interlacedPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	var out bytes.Buffer
	chunk := func(kind string, data []byte) {
		_ = binary.Write(&out, binary.BigEndian, uint32(len(data)))
		sum := crc32.NewIEEE()
		sum.Write([]byte(kind))
		sum.Write(data)
		out.WriteString(kind)
		out.Write(data)
		_ = binary.Write(&out, binary.BigEndian, sum.Sum32())
	}
	out.WriteString("\x89PNG\r\n\x1a\n")
	header := make([]byte, 13)
	binary.BigEndian.PutUint32(header, uint32(width))
	binary.BigEndian.PutUint32(header[4:], uint32(height))
	header[8], header[9], header[12] = 8, 2, 1 // 8 bits, RGB, interlaced
	chunk("IHDR", header)
	var pixels bytes.Buffer
	z := zlib.NewWriter(&pixels)
	// Adam7's seven passes: first column and row, and the steps between them
	for _, pass := range [7][4]int{{0, 0, 8, 8}, {4, 0, 8, 8}, {0, 4, 4, 8}, {2, 0, 4, 4}, {0, 2, 2, 4}, {1, 0, 2, 2}, {0, 1, 1, 2}} {
		columns, rows := (width-pass[0]+pass[2]-1)/pass[2], (height-pass[1]+pass[3]-1)/pass[3]
		if columns <= 0 || rows <= 0 {
			continue
		}
		row := make([]byte, 1+3*columns) // filter type 0 and the pixels
		for range rows {
			if _, err := z.Write(row); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	chunk("IDAT", pixels.Bytes())
	chunk("IEND", nil)
	return out.Bytes()
}

func TestRescannedAfter10Minutes(t *testing.T) {
	f := newFrame(t)
	now := time.Now()
	f.Photos.Clock = func() time.Time { return now }
	f.photo("a.jpg")
	if got := len(f.ids()); got != 1 {
		t.Errorf("%d photos, want 1", got)
	}
	f.photo("b.jpg")
	if got := len(f.ids()); got != 1 {
		t.Errorf("%d photos before the next scan, want 1", got)
	}
	now = now.Add(10*time.Minute + time.Second)
	if got := len(f.ids()); got != 2 {
		t.Errorf("%d photos after it, want 2", got)
	}
}

func TestPruneKeepsUnderLimit(t *testing.T) {
	cache := t.TempDir()
	for age, name := range []string{"old.jpg", "mid.jpg", "new.jpg", "other.txt"} {
		path := filepath.Join(cache, name)
		if err := os.WriteFile(path, bytes.Repeat([]byte("x"), 600), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, time.Unix(int64(1000+age), 0), time.Unix(int64(1000+age), 0)); err != nil {
			t.Fatal(err)
		}
	}
	wall.Prune(cache, 1300)
	left, _ := filepath.Glob(cache + "/*")
	if want := []string{cache + "/mid.jpg", cache + "/new.jpg", cache + "/other.txt"}; !slices.Equal(left, want) {
		t.Errorf("left %q, want %q", left, want)
	}
}

func TestNoFolder404(t *testing.T) {
	// /dev/null is what docker-compose.yml mounts without a PHOTO_FOLDER
	for _, env := range []map[string]string{nil, {"PHOTO_DIR": "/dev/null"}} {
		w := apitest.New(t, env)
		w.Get("/api/wall/photos").Want(404, "no_photos")
		w.Get("/api/wall/photos/0123456789abcdef").Want(404, "photo_not_found")
	}
}

func TestPhotosRefusedThroughTunnel(t *testing.T) {
	f := newFrame(t)
	f.photo("a.jpg")
	id := f.onlyID()
	f.Get("/api/wall/photos", apitest.Tunnel).Want(403, "login_at_home_only")
	f.Get("/api/wall/photos/"+id, apitest.Tunnel).Want(403, "login_at_home_only")
}

// iPhone photos are Display P3: without their profile they look washed out (the profile is no private data).
func TestColourProfileKept(t *testing.T) {
	f := newFrame(t)
	f.sample("p3.jpg")
	want := iccProfile(sample(t, "p3.jpg"))
	if got := iccProfile(f.show(f.onlyID()).Body); len(want) == 0 || !bytes.Equal(got, want) {
		t.Errorf("a profile of %d bytes, want the photo's %d", len(got), len(want))
	}
}

// iccProfile is the colour profile of a JPEG: the APP2 "ICC_PROFILE" segments, joined.
func iccProfile(data []byte) (profile []byte) {
	for i := 2; i+4 <= len(data) && data[i] == 0xFF && data[i+1] != 0xDA; {
		end := i + 2 + int(data[i+2])<<8 + int(data[i+3])
		if segment := data[i+4 : end]; data[i+1] == 0xE2 && bytes.HasPrefix(segment, []byte("ICC_PROFILE\x00")) {
			profile = append(profile, segment[14:]...) // after the name, the chunk's number and their count
		}
		i = end
	}
	return profile
}

func TestBrokenPhotoNotDecodedAgain(t *testing.T) {
	f := newFrame(t)
	f.file("sub/broken.jpg", []byte("not a photo"))
	id := f.onlyID()
	f.show(id).Want(404, "photo_not_found")
	f.show(id).Want(404, "photo_not_found")
	if len(f.opened) != 1 {
		t.Errorf("decoded %d times, want once", len(f.opened))
	}
	logged := f.Logs()
	if strings.Count(logged, "can't be shown") != 1 || !strings.Contains(logged, "sub/broken.jpg") || strings.Contains(logged, f.folder) {
		t.Errorf("logged %q, want its path in the folder, once", logged)
	}
}

// Only what Fit calls unreadable is bad for good: after any other error it is tried again. The errors here are made up:
// the real Fit says unreadable of a file without read permission too, and that photo stays hidden until a restart or a
// change of the file, as in Python.
func TestAPhotoIsTriedAgainAfterAnyOtherTrouble(t *testing.T) {
	f := newFrame(t)
	f.photo("sub/a.jpg")
	id := f.onlyID()
	fit := f.Photos.Fit
	for _, trouble := range []error{
		errors.New("no memory for now"), &os.PathError{Op: "open", Path: f.folder + "/sub/a.jpg", Err: syscall.EACCES},
	} {
		before := f.Logs()
		f.Photos.Fit = func(context.Context, string) ([]byte, error) { return nil, trouble }
		for range 3 {
			f.show(id).Want(404, "photo_not_found")
		}
		logged := strings.TrimPrefix(f.Logs(), before)
		if strings.Count(logged, "can't be shown") != 1 || !strings.Contains(logged, "sub/a.jpg") || strings.Contains(logged, f.folder) {
			t.Errorf("%v: logged %q, want its path in the folder, once", trouble, logged)
		}
		f.Photos.Fit = fit
		f.show(id).Want(200, "")
		if err := os.RemoveAll(f.cacheDir()); err != nil {
			t.Fatal(err)
		}
	}
	// A wrapped "can't be read" is one, too
	f.Photos.Fit = func(context.Context, string) ([]byte, error) {
		return nil, fmt.Errorf("a.jpg: %w", pictures.ErrUnreadable)
	}
	f.show(id).Want(404, "photo_not_found")
	f.Photos.Fit = fit
	f.show(id).Want(404, "photo_not_found")
}

// A photo moved away just as it was opened is nothing to log.
func TestAPhotoGoneWhileOpenedIsNotLogged(t *testing.T) {
	f := newFrame(t)
	f.photo("a.jpg")
	id := f.onlyID()
	f.Photos.Fit = func(context.Context, string) ([]byte, error) {
		return nil, &os.PathError{Op: "open", Path: "a.jpg", Err: syscall.ENOENT}
	}
	f.show(id).Want(404, "photo_not_found")
	if strings.Contains(f.Logs(), "can't be shown") {
		t.Errorf("logged %q", f.Logs())
	}
}

// What a killed hub left behind, this one's and Python's, goes with the next photo that is scaled.
func TestLeftoversGoFromTheCache(t *testing.T) {
	f := newFrame(t)
	f.photo("a.jpg")
	if err := os.MkdirAll(f.cacheDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"0f.jpg.tmp", "0f.7.139872.tmp", "kept.txt"} {
		if err := os.WriteFile(filepath.Join(f.cacheDir(), name), []byte("half a photo"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f.show(f.onlyID()).Want(200, "")
	names := f.cached()
	if len(names) != 2 || !slices.Contains(names, "kept.txt") || slices.ContainsFunc(names, func(n string) bool { return strings.HasSuffix(n, ".tmp") }) {
		t.Errorf("in the cache: %q, want the photo and kept.txt", names)
	}
}

// A broken file that is replaced (new size and time) is tried again.
func TestFixedPhotoShownAgain(t *testing.T) {
	f := newFrame(t)
	f.file("later.jpg", []byte("not a photo"))
	id := f.onlyID()
	f.show(id).Want(404, "photo_not_found")
	f.photo("later.jpg")
	f.show(id).Want(200, "")
}

func TestOneBadFileLeavesTheOthers(t *testing.T) {
	f := newFrame(t)
	f.photo("good.jpg")
	good := f.onlyID()
	f = newFrame(t)
	f.photo("good.jpg")
	f.sample("png_bomb.png")
	whole := red(t, 400, 300, false)
	f.file("half.jpg", whole[:len(whole)/2])
	if err := os.Mkdir(filepath.Join(f.folder, "x.jpg"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A folder is no photo, whatever its name: it isn't in the list, and its id is unknown
	const folderID = "8f3c0b8403ec9a70"
	ids := f.ids()
	if len(ids) != 3 || slices.Contains(ids, folderID) {
		t.Fatalf("listed %q, want the three files", ids)
	}
	statuses := map[int]int{}
	for range 2 {
		for _, id := range append(ids, folderID) {
			got := f.show(id)
			statuses[got.Status]++
			if (got.Status == 200) != (id == good) {
				t.Errorf("%s: %d %s", id, got.Status, got.Body)
			}
		}
	}
	if statuses[200] != 2 || statuses[404] != 6 {
		t.Errorf("twice: %v, want three 404 and one 200 each time", statuses)
	}
	for _, name := range []string{"png_bomb.png", "half.jpg"} {
		if n := strings.Count(f.Logs(), name); n != 1 {
			t.Errorf("%s is logged %d times, want once", name, n)
		}
	}
}

// A name from an old camera or a Windows archive that isn't UTF-8: Python can't list the folder at all then.
func TestANameThatIsNotUTF8(t *testing.T) {
	f := newFrame(t)
	f.photo("a.jpg")
	f.photo("Z\xfcrich.jpg")
	ids := f.ids()
	if len(ids) != 2 {
		t.Fatalf("%d photos, want 2", len(ids))
	}
	for _, id := range ids {
		f.show(id).Want(200, "")
	}
}

// As os.walk and stat treat them in Python: a link to a file counts as the file, one to a folder isn't followed, and one
// to nothing is listed and can't be shown.
func TestSymlinks(t *testing.T) {
	f := newFrame(t)
	elsewhere := newFrame(t)
	elsewhere.photo("b.jpg")
	link := func(to, name string) {
		t.Helper()
		if err := os.Symlink(to, filepath.Join(f.folder, name)); err != nil {
			t.Fatal(err)
		}
	}
	link(filepath.Join(elsewhere.folder, "b.jpg"), "file.jpg")
	link(elsewhere.folder, "folder")
	link(elsewhere.folder, "folder.jpg")
	link("nowhere", "broken.jpg")
	ids := f.ids()
	statuses := map[int]int{}
	for _, id := range ids {
		statuses[f.show(id).Status]++
	}
	if len(ids) != 2 || statuses[200] != 1 || statuses[404] != 1 {
		t.Errorf("%d photos, answered %v; want two, one of them shown", len(ids), statuses)
	}
	// The photo folder itself may be one
	through := filepath.Join(t.TempDir(), "photos")
	if err := os.Symlink(elsewhere.folder, through); err != nil {
		t.Fatal(err)
	}
	w := apitest.New(t, map[string]string{"PHOTO_DIR": through + "/"})
	if got := w.Get("/api/wall/photos").JSON()["ids"].([]any); len(got) != 1 {
		t.Errorf("%d photos through the link, want 1", len(got))
	}
}

// Opening a pipe would wait for ever, and every other photo with it.
func TestAPipeIsNoPhoto(t *testing.T) {
	f := newFrame(t)
	if err := syscall.Mkfifo(filepath.Join(f.folder, "pipe.jpg"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.show(f.onlyID()).Want(404, "photo_not_found")
	if len(f.opened) != 0 {
		t.Error("it was opened")
	}
}

func needsPermissions(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Fatal("root reads and writes every folder: run the tests as an ordinary user, as scripts/go-dev.sh does")
	}
}

// lock takes all rights away from the folder but these, until the test ends.
func lock(t *testing.T, folder string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(folder, mode); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(folder, 0o755) })
}

func TestUnreadableFolderLogged(t *testing.T) {
	needsPermissions(t)
	f := newFrame(t)
	f.photo("a.jpg")
	lock(t, f.folder, 0)
	if got := f.ids(); len(got) != 0 {
		t.Errorf("%d photos, want none", len(got))
	}
	logged := f.Logs()
	if !strings.Contains(logged, "The photo folder can't be read") || !strings.Contains(logged, "permission denied") ||
		strings.Contains(logged, f.folder) {
		t.Errorf("logged %q", logged)
	}
}

func TestUnreadableSubfolderLoggedOthersShown(t *testing.T) {
	needsPermissions(t)
	f := newFrame(t)
	f.photo("a.jpg")
	f.photo("sub/private/b.jpg")
	lock(t, filepath.Join(f.folder, "sub/private"), 0)
	if got := f.ids(); len(got) != 1 {
		t.Errorf("%d photos, want 1", len(got))
	}
	logged := f.Logs()
	if !strings.Contains(logged, "sub/private") || !strings.Contains(logged, "permission denied") || strings.Contains(logged, f.folder) {
		t.Errorf("logged %q", logged)
	}
}

// slowly makes every photo wait in the middle of its scaling: it is sent to begun, and goes on when done is closed.
func (f *frame) slowly() (begun chan string, done chan struct{}) {
	begun, done = make(chan string, 10), make(chan struct{})
	fit := f.Photos.Fit
	f.Photos.Fit = func(ctx context.Context, path string) ([]byte, error) {
		begun <- filepath.Base(path)
		<-done
		return fit(ctx, path)
	}
	return begun, done
}

func TestOnePhotoAtATime(t *testing.T) {
	f := newFrame(t)
	f.photo("a.jpg")
	ready := f.onlyID()
	f.show(ready).Want(200, "") // in the cache
	f.photo("b.jpg")
	f.photo("c.jpg")
	later := time.Now().Add(time.Hour)
	f.Photos.Clock = func() time.Time { return later }
	ids := slices.DeleteFunc(f.ids(), func(id string) bool { return id == ready })
	begun, done := f.slowly()

	answers := make(chan *apitest.Response, 3)
	first, second := ids[0], ids[1]
	go func() { answers <- f.Device().Get("/api/wall/photos/" + first) }()
	<-begun
	// Another one, and the same one again
	go func() { answers <- f.Device().Get("/api/wall/photos/" + second) }()
	go func() { answers <- f.Device().Get("/api/wall/photos/" + first) }()
	// Who gives up waiting gets nothing, and the photo isn't taken for a bad one
	short, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if path, ok := f.Photos.Scaled(short, second); ok {
		t.Errorf("given up, but got %s", path)
	}
	// Meanwhile nobody else waits
	f.Login(apitest.Admin)
	f.Get("/api/me").Want(200, "")
	f.show(ready).Want(200, "")
	if got := len(f.ids()); got != 3 {
		t.Errorf("%d photos, want 3", got)
	}
	if len(begun) != 0 {
		t.Errorf("%s is scaled at the same time", <-begun)
	}
	close(done)
	for range 3 {
		(<-answers).Want(200, "")
	}
	if len(f.opened) != 3 { // a, then b and c once each
		t.Errorf("decoded %q, want each once", f.opened)
	}
}

func TestACancelledRequestLeavesThePhotoGood(t *testing.T) {
	f := newFrame(t)
	f.photo("a.jpg")
	id := f.onlyID()
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	f.Photos.Scaled(gone, id)
	late, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	f.Photos.Scaled(late, id)
	// Just before the decoding
	begun, done := f.slowly()
	leaving, leave := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() { defer close(ended); f.Photos.Scaled(leaving, id) }()
	<-begun
	leave()
	close(done)
	<-ended
	f.show(id).Want(200, "")
	if f.Logs() != "" {
		t.Errorf("logged %q", f.Logs())
	}
}

// A disk that takes no files is no fault of the photo: it is shown as soon as there is room.
func TestAReadOnlyDiskIsNotThePhotosFault(t *testing.T) {
	needsPermissions(t)
	f := newFrame(t)
	f.photo("a.jpg")
	f.photo("b.jpg")
	ids := f.ids()
	f.show(ids[0]).Want(200, "")
	lock(t, f.cacheDir(), 0o555)
	f.show(ids[1]).Want(404, "photo_not_found")
	f.show(ids[1]).Want(404, "photo_not_found")
	// What is there is still shown
	f.show(ids[0]).Want(200, "")
	if len(f.opened) != 1 {
		t.Errorf("decoded %d photos, want none for a disk that can't keep them", len(f.opened)-1)
	}
	logged := f.Logs()
	if strings.Count(logged, "permission denied") != 1 || strings.Contains(logged, "can't be shown") || strings.Contains(logged, f.folder) {
		t.Errorf("logged %q, want the disk's fault once", logged)
	}
	if err := os.Chmod(f.cacheDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	f.show(ids[1]).Want(200, "")
}

// A disk that is full in the middle of a file: nothing of it stays. The limit on a file's size plays the full disk. It
// also holds for the log of "go test" itself, so it must be far above that one's size: noise makes a photo larger still.
func TestAFullDiskIsNotThePhotosFault(t *testing.T) {
	const limit = 1 << 20
	f := newFrame(t)
	noise := image.NewRGBA(image.Rect(0, 0, 1920, 1440))
	random := rand.New(rand.NewPCG(1, 2))
	for i := range noise.Pix {
		noise.Pix[i] = uint8(random.Uint32()) | uint8(i%4/3*255) // every fourth is the opacity: full
	}
	var content bytes.Buffer
	if err := jpeg.Encode(&content, noise, nil); err != nil {
		t.Fatal(err)
	}
	f.file("a.jpg", content.Bytes())
	id := f.onlyID()
	var before syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &before); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: limit, Max: before.Max}); err != nil {
		t.Fatal(err)
	}
	got := f.show(id)
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &before); err != nil {
		t.Fatal(err)
	}
	got.Want(404, "photo_not_found")
	if names := f.cached(); len(names) != 0 {
		t.Errorf("left in the cache: %q", names)
	}
	if logged := f.Logs(); !strings.Contains(logged, "file too large") || strings.Contains(logged, "can't be shown") {
		t.Errorf("logged %q, want the disk's fault", logged)
	}
	if got := f.show(id); got.Status != 200 || len(got.Body) < limit+limit/4 {
		t.Errorf("%d with %d bytes, want the photo, larger than the limit", got.Status, len(got.Body))
	}
}
