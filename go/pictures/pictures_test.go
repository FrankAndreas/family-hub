package pictures_test

// Turning an upload into the stored picture, with the samples in testdata/ (generated, no real photos). Outputs are
// compared by format, size (± 1 px) and colour, never with stored bytes: those change with libvips' version.

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/image/bmp"
	"golang.org/x/image/webp"

	"github.com/frankandreas/family-hub/go/pictures"
)

// survey and inventory are the options of the two apps the package was made for.
var (
	survey = pictures.Options{
		Formats:   []pictures.Format{pictures.JPEG, pictures.PNG, pictures.WebP, pictures.GIF, pictures.HEIC},
		MaxPixels: 89478485, Edge: 1600, ThumbEdge: 400,
		Output: pictures.OutputWebP, Quality: 82, ThumbQuality: 82,
	}
	inventory = pictures.Options{
		Formats:   []pictures.Format{pictures.JPEG, pictures.PNG, pictures.WebP, pictures.HEIC},
		MaxPixels: 64_000_000, Edge: 1600, ThumbEdge: 320,
		Output: pictures.OutputJPEG, Quality: 85, ThumbQuality: 80,
	}
)

func TestMain(m *testing.M) {
	if err := pictures.Start(); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

func sample(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// chunks are the RIFF chunks of a WebP file: "VP8 "/"VP8L"/"VP8X", and "EXIF", "XMP ", "ICCP" for metadata.
func chunks(t *testing.T, data []byte) []string {
	t.Helper()
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		t.Fatalf("not a WebP file: % x", data[:min(len(data), 12)])
	}
	var out []string
	for rest := data[12:]; len(rest) >= 8; {
		size := int(binary.LittleEndian.Uint32(rest[4:8]))
		out = append(out, string(rest[:4]))
		rest = rest[min(len(rest), 8+size+size%2):]
	}
	return out
}

// webpSize is the size of a WebP file, which must be one (a single frame, no metadata).
func webpSize(t *testing.T, data []byte) (int, int) {
	t.Helper()
	for _, c := range chunks(t, data) {
		if c == "EXIF" || c == "XMP " || c == "ICCP" || c == "ANIM" {
			t.Errorf("the WebP holds a %q chunk", c)
		}
	}
	cfg, err := webp.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("not a readable WebP: %v", err)
	}
	return cfg.Width, cfg.Height
}

// decodedJPEG is the picture in a JPEG file, which must be one, in colour and without metadata.
func decodedJPEG(t *testing.T, data []byte) image.Image {
	t.Helper()
	for _, marker := range []string{"Exif", "ICC_PROFILE", "http://ns.adobe.com/xap"} {
		if bytes.Contains(data, []byte(marker)) {
			t.Errorf("the JPEG holds %q", marker)
		}
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("not a readable JPEG: %v", err)
	}
	if img.ColorModel() != color.YCbCrModel {
		t.Errorf("the JPEG's colour model is %T, want YCbCr", img)
	}
	return img
}

// rgb is the colour of a pixel, 0 to 255 per channel.
func rgb(img image.Image, x, y int) [3]int {
	r, g, b, _ := img.At(x, y).RGBA()
	return [3]int{int(r >> 8), int(g >> 8), int(b >> 8)}
}

func centre(img image.Image) [3]int { return rgb(img, img.Bounds().Dx()/2, img.Bounds().Dy()/2) }

// within: every channel of got is at most tolerance away from want.
func within(got, want [3]int, tolerance int) bool {
	for i := range got {
		if max(got[i]-want[i], want[i]-got[i]) > tolerance {
			return false
		}
	}
	return true
}

// near: a and b differ by at most a pixel (Pillow and libvips round sizes their own way).
func near(a, b int) bool { return a-b <= 1 && b-a <= 1 }

func processed(t *testing.T, data []byte, o pictures.Options) pictures.Processed {
	t.Helper()
	p, err := pictures.Process(context.Background(), data, o)
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	return p
}

func unreadable(t *testing.T, data []byte, o pictures.Options) {
	t.Helper()
	if _, err := pictures.Process(context.Background(), data, o); !errors.Is(err, pictures.ErrUnreadable) {
		t.Fatalf("err = %v, want ErrUnreadable", err)
	}
}

func TestUploadIsStoredWebPShrunkUprightWithoutMetadata(t *testing.T) {
	p := processed(t, sample(t, "jpeg_3000x1000_orientation6_gps.jpg"), survey)
	w, h := webpSize(t, p.Content)
	// Orientation 6: turned a quarter, so the wide photo stands upright (Pillow: 533x1600)
	if !near(w, 533) || h != 1600 {
		t.Errorf("content %dx%d, want 533x1600 upright", w, h)
	}
	if p.Width != w || p.Height != h {
		t.Errorf("Processed says %dx%d, the WebP is %dx%d", p.Width, p.Height, w, h)
	}
	if tw, th := webpSize(t, p.Thumb); !near(tw, 133) || th != 400 {
		t.Errorf("thumb %dx%d, want 133x400 upright", tw, th)
	}
}

func TestJPEGOutputIsAnUprightJPEGWithoutMetadata(t *testing.T) {
	data := sample(t, "jpeg_3000x1000_orientation6_gps.jpg")
	if !bytes.Contains(data, []byte("Exif")) {
		t.Fatal("the sample has no metadata to lose")
	}
	p := processed(t, data, inventory)
	size := decodedJPEG(t, p.Content).Bounds().Size()
	if !near(size.X, 533) || !near(size.Y, 1600) {
		t.Errorf("content %v, want 533x1600 upright", size)
	}
	if p.Width != size.X || p.Height != size.Y {
		t.Errorf("Processed says %dx%d, the JPEG is %v", p.Width, p.Height, size)
	}
	if thumb := decodedJPEG(t, p.Thumb).Bounds().Size(); !near(thumb.X, 107) || thumb.Y != 320 {
		t.Errorf("thumb %v, want 107x320 upright", thumb)
	}
}

func TestSizesAreKeptOrShrunkAsPillowDoes(t *testing.T) {
	for _, c := range []struct {
		name                 string
		w, h, thumbW, thumbH int
	}{
		{"jpeg.jpg", 300, 200, 300, 200},
		{"png.png", 300, 200, 300, 200},
		{"jpeg_800x600.jpg", 800, 600, 400, 300},
		{"jpeg_2000x1500.jpg", 1600, 1200, 400, 300},
	} {
		p := processed(t, sample(t, c.name), survey)
		w, h := webpSize(t, p.Content)
		tw, th := webpSize(t, p.Thumb)
		if !near(w, c.w) || !near(h, c.h) || !near(tw, c.thumbW) || !near(th, c.thumbH) {
			t.Errorf("%s: %dx%d, thumb %dx%d; Pillow %dx%d, %dx%d", c.name, w, h, tw, th, c.w, c.h, c.thumbW, c.thumbH)
		}
	}
}

// Each of the two qualities changes its own file and not the other.
func TestQualityAndThumbQualityAreUsed(t *testing.T) {
	data := sample(t, "jpeg_800x600.jpg")
	for _, o := range []pictures.Options{survey, inventory} {
		usual := processed(t, data, o)
		other := o
		other.Quality = 20
		p := processed(t, data, other)
		if bytes.Equal(p.Content, usual.Content) || !bytes.Equal(p.Thumb, usual.Thumb) {
			t.Errorf("%s: Quality must change the content, and only that", o.Output)
		}
		other = o
		other.ThumbQuality = 20
		p = processed(t, data, other)
		if !bytes.Equal(p.Content, usual.Content) || bytes.Equal(p.Thumb, usual.Thumb) {
			t.Errorf("%s: ThumbQuality must change the thumbnail, and only that", o.Output)
		}
	}
}

func TestHeicIsAccepted(t *testing.T) {
	p := processed(t, sample(t, "heic.heic"), survey)
	if w, h := webpSize(t, p.Content); !near(w, 300) || !near(h, 200) {
		t.Errorf("HEIC stored as %dx%d", w, h)
	}
}

func TestWebPIsAccepted(t *testing.T) {
	stored := processed(t, sample(t, "png.png"), survey)
	if w, h := webpSize(t, processed(t, stored.Content, survey).Content); w != 300 || h != 200 {
		t.Errorf("WebP stored as %dx%d", w, h)
	}
}

func TestGifKeepsItsFirstFrame(t *testing.T) {
	p := processed(t, sample(t, "gif_two_frames.gif"), survey)
	webpSize(t, p.Content) // one frame: no ANIM chunk
	img, err := webp.Decode(bytes.NewReader(p.Content))
	if err != nil {
		t.Fatal(err)
	}
	if c := centre(img); c[0] <= 200 || c[2] >= 60 {
		t.Errorf("middle pixel %v, want the red first frame", c)
	}
}

// Pictures that are no plain RGB come out as ordinary colour JPEGs that every browser shows.
func TestUnusualPicturesBecomeRGBJPEGs(t *testing.T) {
	red, grey := [3]int{200, 30, 30}, [3]int{128, 128, 128}
	for name, want := range map[string][3]int{"grey.jpg": grey, "grey16.png": grey, "transparent.png": red} {
		p := processed(t, sample(t, name), inventory)
		for part, data := range map[string][]byte{"content": p.Content, "thumb": p.Thumb} {
			if got := centre(decodedJPEG(t, data)); !within(got, want, 12) {
				t.Errorf("%s: the %s's centre is %v, want %v", name, part, got, want)
			}
		}
	}
	// CMYK: libvips converts through a profile, so the red is not exactly Pillow's
	p := processed(t, sample(t, "cmyk.jpg"), inventory)
	for part, data := range map[string][]byte{"content": p.Content, "thumb": p.Thumb} {
		if got := centre(decodedJPEG(t, data)); got[0] <= 150 || got[1] >= 90 || got[2] >= 90 {
			t.Errorf("cmyk.jpg: the %s's centre is %v, want a clear red", part, got)
		}
	}
}

func TestTransparencyBecomesWhiteInAJPEG(t *testing.T) {
	p := processed(t, sample(t, "transparent.png"), inventory)
	if got := rgb(decodedJPEG(t, p.Content), 1, 1); !within(got, [3]int{255, 255, 255}, 12) {
		t.Errorf("the transparent corner is %v, want white", got)
	}
}

// Black text on a transparent background stays readable: the page becomes white, not black like the ink.
func TestBlackInkOnATransparentBackgroundStaysReadable(t *testing.T) {
	drawing := image.NewNRGBA(image.Rect(0, 0, 640, 400)) // transparent all over, with black underneath
	draw.Draw(drawing, image.Rect(220, 100, 420, 300), image.Black, image.Point{}, draw.Src)
	var buf bytes.Buffer
	if err := png.Encode(&buf, drawing); err != nil {
		t.Fatal(err)
	}
	p := processed(t, buf.Bytes(), inventory)
	for part, data := range map[string][]byte{"content": p.Content, "thumb": p.Thumb} {
		img := decodedJPEG(t, data)
		if page := rgb(img, 10, 10); min(page[0], page[1], page[2]) < 240 {
			t.Errorf("the %s's background is %v, want white", part, page)
		}
		if ink := centre(img); max(ink[0], ink[1], ink[2]) > 30 {
			t.Errorf("the %s's ink is %v, want black", part, ink)
		}
	}
}

// The apps find a picture uploaded twice by the hash of its content.
func TestTheSamePictureProcessesToTheSameBytes(t *testing.T) {
	data := sample(t, "jpeg.jpg")
	for _, o := range []pictures.Options{survey, inventory} {
		if !bytes.Equal(processed(t, data, o).Content, processed(t, data, o).Content) {
			t.Errorf("%s: two results from one picture", o.Output)
		}
	}
}

func TestNotAnImageIsRefused(t *testing.T) {
	unreadable(t, []byte("<!doctype html><html><body>no picture</body></html>"), survey)
	unreadable(t, []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="10" height="10"></svg>`), survey)
	unreadable(t, nil, survey)
}

func TestFormatsThatCanNotBeAskedForAreRefused(t *testing.T) {
	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 30, 20))
	img.Set(1, 1, color.RGBA{200, 60, 40, 255})
	if err := bmp.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	unreadable(t, buf.Bytes(), survey)
	// AVIF: libheif opens it as it opens HEIC
	unreadable(t, sample(t, "avif.avif"), survey)
}

func TestAFormatNotAskedForIsUnreadable(t *testing.T) {
	unreadable(t, sample(t, "gif_two_frames.gif"), inventory)
}

func TestTruncatedJpegIsRefused(t *testing.T) {
	data := sample(t, "jpeg_800x600.jpg")
	unreadable(t, data[:len(data)/2], survey)
	unreadable(t, data[:len(data)/2], inventory)
}

// Only truncation fails: a warning Pillow ignores (stray bytes before a JPEG marker) is no reason to refuse.
func TestAJpegWithStrayBytesIsAccepted(t *testing.T) {
	if w, h := webpSize(t, processed(t, sample(t, "jpeg_stray_bytes.jpg"), survey).Content); w != 300 || h != 200 {
		t.Errorf("stored %dx%d", w, h)
	}
}

func TestDecompressionBombIsRefused(t *testing.T) {
	unreadable(t, sample(t, "png_bomb.png"), survey)
}

func TestPictureJustOverThePixelLimitIsRefused(t *testing.T) {
	// 9460 × 9460: just over Pillow's MAX_IMAGE_PIXELS, the survey's limit
	unreadable(t, sample(t, "png_just_over_the_pixel_limit.png"), survey)
}

func TestMorePixelsThanAllowedIsUnreadable(t *testing.T) {
	data := sample(t, "jpeg_800x600.jpg")
	o := inventory
	o.MaxPixels = 479_999
	unreadable(t, data, o)
	o.MaxPixels = 480_000
	processed(t, data, o)
}

// Pillow trips over this JPEG's EXIF (a rational stored as text) while turning it; libvips reads it, so it is stored
// upright.
func TestPictureWithDamagedExifIsStoredUpright(t *testing.T) {
	p := processed(t, sample(t, "jpeg_broken_exif.jpg"), survey)
	if w, h := webpSize(t, p.Content); w != 20 || h != 30 {
		t.Errorf("stored %dx%d, want 20x30 (turned by orientation 6)", w, h)
	}
}

// A mistake in the app, not in the picture: it must not look like a bad upload, whatever the upload is.
func TestOptionsThatCanNotWorkAreRefused(t *testing.T) {
	good := sample(t, "jpeg.jpg")
	for name, change := range map[string]func(*pictures.Options){
		"TestUnknownOutputIsRefused": func(o *pictures.Options) { o.Output = "" },
		"no formats":                 func(o *pictures.Options) { o.Formats = nil },
		"unknown format":             func(o *pictures.Options) { o.Formats = []pictures.Format{pictures.JPEG, "avif"} },
		"no pixels":                  func(o *pictures.Options) { o.MaxPixels = 0 },
		"no edge":                    func(o *pictures.Options) { o.Edge = 0 },
		"no thumb edge":              func(o *pictures.Options) { o.ThumbEdge = 0 },
		"quality 0":                  func(o *pictures.Options) { o.Quality = 0 },
		"quality 101":                func(o *pictures.Options) { o.Quality = 101 },
		"thumb quality 0":            func(o *pictures.Options) { o.ThumbQuality = 0 },
		"thumb quality 101":          func(o *pictures.Options) { o.ThumbQuality = 101 },
	} {
		t.Run(name, func(t *testing.T) {
			o := inventory
			change(&o)
			for _, data := range [][]byte{good, nil} {
				_, err := pictures.Process(context.Background(), data, o)
				if err == nil || errors.Is(err, pictures.ErrUnreadable) {
					t.Errorf("%d bytes: err = %v, want an error other than ErrUnreadable", len(data), err)
				}
			}
		})
	}
	o := inventory
	o.MaxPixels, o.Edge, o.ThumbEdge, o.Quality, o.ThumbQuality = 60_000, 1, 1, 1, 100
	processed(t, good, o) // 300x200: the limits themselves are allowed
}

// One picture is decoded at a time: its copies and decode (in C, outside GOMEMLIMIT) are what bounds an upload's
// memory, and the NAS has little.
func TestOnePictureIsProcessedAtATime(t *testing.T) {
	var inside, most atomic.Int32
	defer pictures.WhileProcessing(func() {
		n := inside.Add(1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		time.Sleep(5 * time.Millisecond)
		inside.Add(-1)
	})()
	data := sample(t, "jpeg.jpg")
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if _, err := pictures.Process(context.Background(), data, survey); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if most.Load() != 1 {
		t.Fatalf("%d pictures processed at once", most.Load())
	}
}

// A request that gives up while waiting for the slot leaves the queue at once.
func TestACancelledWaiterLeavesTheQueue(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	defer pictures.WhileProcessing(func() {
		entered <- struct{}{}
		<-release
	})()
	data := sample(t, "jpeg.jpg")
	done := make(chan error, 1)
	go func() {
		_, err := pictures.Process(context.Background(), data, survey)
		done <- err
	}()
	<-entered
	ctx, cancel := context.WithCancel(context.Background())
	waited := make(chan error, 1)
	go func() {
		_, err := pictures.Process(ctx, data, survey)
		waited <- err
	}()
	cancel()
	select {
	case err := <-waited:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("the cancelled waiter: %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("the cancelled waiter still waits")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// After every picture, read or refused, the C memory libvips freed goes back to the system (malloc_trim), while the
// slot is still held so no other picture is being decoded meanwhile.
func TestFreedMemoryIsGivenBackAfterEachPicture(t *testing.T) {
	var calls, outside int
	defer pictures.AfterProcessing(func(held bool) {
		calls++
		if !held {
			outside++
		}
	})()
	processed(t, sample(t, "jpeg.jpg"), survey)
	unreadable(t, []byte("not a picture"), survey)
	if calls != 2 || outside != 0 {
		t.Errorf("%d calls, %d outside the slot", calls, outside)
	}
}
