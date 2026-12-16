package pictures_test

// Fitting a picture file into a box, for the hub's wall photos: upright, never enlarged, no metadata but the colour
// profile.

import (
	"bytes"
	"context"
	"errors"
	"image/jpeg"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/frankandreas/family-hub/go/pictures"
)

var wall = pictures.FitOptions{
	Formats:   []pictures.Format{pictures.JPEG, pictures.PNG, pictures.WebP, pictures.HEIC},
	MaxPixels: 178_956_970,
	Width:     1920, Height: 1440,
	Quality: 80,
}

func fit(t *testing.T, name string, o pictures.FitOptions) []byte {
	t.Helper()
	data, err := pictures.Fit(context.Background(), filepath.Join("testdata", name), o)
	if err != nil {
		t.Fatalf("Fit(%s): %v", name, err)
	}
	return data
}

// iccProfile is the colour profile of a JPEG file (nil without one): the APP2 "ICC_PROFILE" segments, joined.
func iccProfile(t *testing.T, data []byte) []byte {
	t.Helper()
	var profile []byte
	for i := 2; i+4 <= len(data) && data[i] == 0xFF; {
		marker, size := data[i+1], int(data[i+2])<<8|int(data[i+3])
		if marker == 0xDA {
			break
		}
		segment := data[i+4 : i+2+size]
		if marker == 0xE2 && bytes.HasPrefix(segment, []byte("ICC_PROFILE\x00")) {
			profile = append(profile, segment[14:]...) // the name, then the chunk's number and count
		}
		i += 2 + size
	}
	return profile
}

func TestFitTurnsShrinksAndDropsMetadata(t *testing.T) {
	data := fit(t, "jpeg_3000x1000_orientation6_gps.jpg", wall)
	if bytes.Contains(data, []byte("Exif")) {
		t.Error("the JPEG holds Exif")
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("not a readable JPEG: %v", err)
	}
	if !near(cfg.Width, 480) || !near(cfg.Height, 1440) {
		t.Errorf("size = %d×%d, want 480×1440", cfg.Width, cfg.Height)
	}
}

func TestFitNeverEnlarges(t *testing.T) {
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(fit(t, "jpeg_800x600.jpg", wall)))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Width != 800 || cfg.Height != 600 {
		t.Errorf("size = %d×%d, want 800×600", cfg.Width, cfg.Height)
	}
}

func TestFitKeepsTheColourProfile(t *testing.T) {
	want := iccProfile(t, sample(t, "p3.jpg"))
	if len(want) == 0 {
		t.Fatal("p3.jpg has no colour profile")
	}
	if got := iccProfile(t, fit(t, "p3.jpg", wall)); !bytes.Equal(got, want) {
		t.Errorf("the profile is %d bytes, want the input's %d", len(got), len(want))
	}
}

func TestFitMakesTransparentWhite(t *testing.T) {
	img, err := jpeg.Decode(bytes.NewReader(fit(t, "transparent.png", wall)))
	if err != nil {
		t.Fatal(err)
	}
	// The far corner: JPEG's ringing around the red square colours the one next to it by a few levels
	if got := rgb(img, 59, 39); !within(got, [3]int{255, 255, 255}, 3) {
		t.Errorf("the transparent corner is %v, want white", got)
	}
}

func TestFitRefuses(t *testing.T) {
	notAPicture := filepath.Join(t.TempDir(), "notes.jpg")
	if err := os.WriteFile(notAPicture, []byte("this is text, not a picture"), 0o600); err != nil {
		t.Fatal(err)
	}
	tooMany := wall
	tooMany.MaxPixels = 479_999
	heicOnly := wall
	heicOnly.Formats = []pictures.Format{pictures.HEIC}
	for name, c := range map[string]struct {
		path string
		o    pictures.FitOptions
	}{
		"a GIF":                  {"testdata/gif_two_frames.gif", wall},
		"too many pixels":        {"testdata/jpeg_800x600.jpg", tooMany},
		"text as a .jpg":         {notAPicture, wall},
		"AVIF":                   {"testdata/avif.avif", heicOnly},
		"a format not asked for": {"testdata/png.png", heicOnly},
	} {
		if _, err := pictures.Fit(context.Background(), c.path, c.o); !errors.Is(err, pictures.ErrUnreadable) {
			t.Errorf("%s: err = %v, want ErrUnreadable", name, err)
		}
	}
	if _, err := pictures.Fit(context.Background(), "testdata/missing.jpg", wall); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a missing file: err = %v, want fs.ErrNotExist", err)
	}
}

func TestFitRefusesOptionsThatCanNotWork(t *testing.T) {
	for name, o := range map[string]pictures.FitOptions{
		"no formats":   {MaxPixels: 1, Width: 1, Height: 1, Quality: 80},
		"no box":       {Formats: wall.Formats, MaxPixels: 1, Quality: 80},
		"quality 101":  {Formats: wall.Formats, MaxPixels: 1, Width: 1, Height: 1, Quality: 101},
		"no max":       {Formats: wall.Formats, Width: 1, Height: 1, Quality: 80},
		"unknown kind": {Formats: []pictures.Format{"bmp"}, MaxPixels: 1, Width: 1, Height: 1, Quality: 80},
	} {
		_, err := pictures.Fit(context.Background(), "testdata/jpeg_800x600.jpg", o)
		if err == nil || errors.Is(err, pictures.ErrUnreadable) {
			t.Errorf("%s: err = %v, want a mistake in the options", name, err)
		}
	}
}

func TestFitReadsPathsWithBrackets(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Urlaub [2024] [x=1]")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "p[1].jpg")
	if err := os.WriteFile(path, sample(t, "jpeg_800x600.jpg"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := pictures.Fit(context.Background(), path, wall); err != nil {
		t.Errorf("Fit: %v", err)
	}
}

func TestFitRefusesATruncatedFile(t *testing.T) {
	data := sample(t, "jpeg_800x600.jpg")
	path := filepath.Join(t.TempDir(), "cut.jpg")
	if err := os.WriteFile(path, data[:len(data)/2], 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := pictures.Fit(context.Background(), path, wall); !errors.Is(err, pictures.ErrUnreadable) {
		t.Errorf("err = %v, want ErrUnreadable", err)
	}
}

// colourSpace is the data colour space a JPEG's profile is for ("RGB ", "GRAY", "CMYK"); "" without a profile.
func colourSpace(t *testing.T, data []byte) string {
	t.Helper()
	profile := iccProfile(t, data)
	if len(profile) < 20 {
		return ""
	}
	return string(profile[16:20])
}

// A profile for CMYK or grey data would tell browsers to read RGB pixels wrongly.
func TestFitKeepsOnlyAProfileForRGB(t *testing.T) {
	for _, name := range []string{"cmyk_profile.jpg", "grey_profile.jpg"} {
		if len(iccProfile(t, sample(t, name))) == 0 {
			t.Fatalf("%s has no colour profile", name)
		}
		if space := colourSpace(t, fit(t, name, wall)); space != "" && space != "RGB " {
			t.Errorf("%s: the output's profile is for %q, want none or RGB", name, space)
		}
	}
}

func TestFitWaitsForItsTurnAndLeavesWhenCancelled(t *testing.T) {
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
		_, err := pictures.Fit(ctx, filepath.Join("testdata", "jpeg_800x600.jpg"), wall)
		waited <- err
	}()
	time.Sleep(50 * time.Millisecond) // so that it waits in the queue
	select {
	case err := <-waited:
		t.Fatalf("Fit did not wait for the picture in the slot: %v", err)
	default:
	}
	cancel()
	select {
	case err := <-waited:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("the cancelled Fit: %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("the cancelled Fit still waits")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestFitWithACancelledContextReturnsItsError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	// Before anything else, a missing file included
	for _, path := range []string{"testdata/jpeg_800x600.jpg", "testdata/missing.jpg"} {
		if _, err := pictures.Fit(ctx, path, wall); !errors.Is(err, context.Canceled) {
			t.Errorf("%s: err = %v, want context.Canceled", path, err)
		}
	}
}
