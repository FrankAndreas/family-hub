// Package pictures turns an uploaded picture into the one an app stores, with libvips: upright, shrunk, without
// metadata (location, camera, colour profile), and with a thumbnail. Each app says in Options which formats it takes
// and what it stores.
//
// The package needs cgo and libvips. Limits on an upload's size in bytes, hashes and error answers are the apps' own.
package pictures

// govips starts libvips; the few calls here go to libvips directly, because govips can't ask a loader to refuse only
// truncated files (fail_on=truncated): its one switch refuses any warning, which Pillow ignores (a JPEG with a few
// stray bytes still opens there).

/*
#cgo pkg-config: vips
#include <malloc.h>
#include <stdlib.h>
#include <vips/vips.h>

// The header only: libvips decodes no pixels until they are asked for.
static VipsImage *pic_header(const void *buf, size_t len) {
	return vips_image_new_from_buffer(buf, len, "", NULL);
}

static const char *pic_string(VipsImage *im, const char *name) {
	const char *out = NULL;
	if (vips_image_get_typeof(im, name) == 0 || vips_image_get_string(im, name, &out))
		return "";
	return out;
}

static const char *pic_loader(VipsImage *im) { return pic_string(im, "vips-loader"); }
static const char *pic_heif_compression(VipsImage *im) { return pic_string(im, "heif-compression"); }

// Upright by the orientation, at most edge × edge, never larger; the first frame or page. Only a truncated file
// fails (Pillow's "image file is truncated"); warnings Pillow ignores are ignored here too.
static int pic_thumbnail(const void *buf, size_t len, int edge, VipsImage **out) {
	return vips_thumbnail_buffer((void *)buf, len, out, edge, "height", edge, "size", VIPS_SIZE_DOWN,
		"option_string", "fail_on=truncated", NULL);
}

static int pic_shrink(VipsImage *in, int edge, VipsImage **out) {
	return vips_thumbnail_image(in, out, edge, "height", edge, "size", VIPS_SIZE_DOWN, NULL);
}

// 8-bit RGB, whatever the picture was (CMYK, grey, 16 bits): what a JPEG for browsers holds. Transparency becomes
// white, so black text on a transparent background stays readable.
static int pic_rgb(VipsImage *in, VipsImage **out) {
	VipsImage *srgb;
	if (vips_colourspace(in, &srgb, VIPS_INTERPRETATION_sRGB, NULL))
		return -1;
	if (!vips_image_hasalpha(srgb)) {
		*out = srgb;
		return 0;
	}
	VipsArrayDouble *white = vips_array_double_newv(1, 255.0);
	int failed = vips_flatten(srgb, out, "background", white, NULL);
	vips_area_unref(VIPS_AREA(white));
	g_object_unref(srgb);
	return failed;
}

// Both without any of the original's metadata (location, camera, profile).
static int pic_webp(VipsImage *in, int quality, void **buf, size_t *len) {
	return vips_webpsave_buffer(in, buf, len, "Q", quality, "keep", VIPS_FOREIGN_KEEP_NONE, NULL);
}

static int pic_jpeg(VipsImage *in, int quality, void **buf, size_t *len) {
	return vips_jpegsave_buffer(in, buf, len, "Q", quality, "keep", VIPS_FOREIGN_KEEP_NONE, NULL);
}
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"unsafe"

	"github.com/davidbyttow/govips/v2/vips"
)

// Format is a kind of picture an upload may be.
type Format string

const (
	JPEG Format = "jpeg"
	PNG  Format = "png"
	WebP Format = "webp"
	GIF  Format = "gif"
	// HEIC is what iPhones take; AVIF, its relative, is not among the formats.
	HEIC Format = "heic"
)

// Output is the format pictures are stored in.
type Output string

const (
	OutputWebP Output = "webp"
	// OutputJPEG has no transparency: it becomes white.
	OutputJPEG Output = "jpeg"
)

// Options are an app's choices. None has a default: Process refuses options with one missing or out of range.
type Options struct {
	// Formats are what an upload may be; anything else is ErrUnreadable.
	Formats []Format
	// MaxPixels is the largest picture opened (width × height), against small files that unpack into giant pictures.
	MaxPixels int64
	// Edge and ThumbEdge are the longest sides of the stored picture and its thumbnail; smaller ones keep their size.
	Edge, ThumbEdge int
	Output          Output
	// Quality and ThumbQuality are the encoder's, 1 to 100.
	Quality, ThumbQuality int
}

// check finds a mistake in the options: the app's, so never ErrUnreadable.
func (o Options) check() error {
	if len(o.Formats) == 0 {
		return errors.New("pictures: no formats")
	}
	for _, f := range o.Formats {
		switch f {
		case JPEG, PNG, WebP, GIF, HEIC:
		default:
			return fmt.Errorf("pictures: unknown format %q", f)
		}
	}
	if o.Output != OutputWebP && o.Output != OutputJPEG {
		return fmt.Errorf("pictures: unknown output %q", o.Output)
	}
	if o.MaxPixels < 1 || o.Edge < 1 || o.ThumbEdge < 1 {
		return fmt.Errorf("pictures: MaxPixels %d, Edge %d and ThumbEdge %d must be at least 1", o.MaxPixels, o.Edge, o.ThumbEdge)
	}
	if o.Quality < 1 || o.Quality > 100 || o.ThumbQuality < 1 || o.ThumbQuality > 100 {
		return fmt.Errorf("pictures: Quality %d and ThumbQuality %d must be 1 to 100", o.Quality, o.ThumbQuality)
	}
	return nil
}

// Processed is the picture to store. Width and Height are Content's.
type Processed struct {
	Content, Thumb []byte
	Width, Height  int
}

// ErrUnreadable means the upload is not a whole picture of the formats asked for, or has too many pixels.
var ErrUnreadable = errors.New("picture unreadable")

// loaders are the formats by the names of libvips' loaders. A loader not listed here (PDF, SVG, TIFF) is never a
// format an app can ask for, though libvips could open it.
var loaders = map[string]Format{
	"jpegload_buffer": JPEG,
	"pngload_buffer":  PNG,
	"webpload_buffer": WebP,
	"gifload_buffer":  GIF,
	"heifload_buffer": HEIC,
}

var startOnce = sync.OnceValue(func() error {
	// Quiet: libvips' warnings would only repeat what the answer says, and nothing of a picture goes to the log
	vips.LoggingSettings(func(string, vips.LogLevel, string) {}, vips.LogLevelError)
	return vips.Startup(&vips.Config{ConcurrencyLevel: 1, MaxCacheFiles: 0, MaxCacheMem: 0, MaxCacheSize: 0})
})

// Start starts libvips once: one thread per operation and no operation cache, so memory stays low. Call it before the
// first Process (at the app's start, and in TestMain).
func Start() error { return startOnce() }

// Process is the picture as stored: upright by its orientation, at most o.Edge on the long side, in o.Output without
// metadata, with a thumbnail. Animated pictures keep their first frame. Colour profiles are dropped without
// converting. Not a picture of o.Formats, a truncated one, or one of more than o.MaxPixels: ErrUnreadable.
// Options that can't work are another error.
//
// One picture is processed at a time (the others wait their turn, or leave with ctx's error when it is cancelled): its
// C copy and its decode are outside GOMEMLIMIT, and a full decode can take some hundred MB.
func Process(ctx context.Context, data []byte, o Options) (Processed, error) {
	if err := o.check(); err != nil {
		return Processed{}, err
	}
	if len(data) == 0 {
		return Processed{}, ErrUnreadable
	}
	if err := ctx.Err(); err != nil {
		return Processed{}, err
	}
	select {
	case slot <- struct{}{}:
	case <-ctx.Done():
		return Processed{}, ctx.Err()
	}
	defer func() { <-slot }()
	// Deferred after the slot's release, so it runs first: still inside the slot, after process unref'd its images
	defer release()
	if whileProcessing != nil {
		whileProcessing()
	}
	return process(data, o)
}

// slot is held while a picture is processed.
var slot = make(chan struct{}, 1)

// whileProcessing: the tests' look inside the slot.
var whileProcessing func()

// release gives the C heap libvips freed back to the system after each picture: glibc keeps freed memory of a
// decode (some ten MB) in its arenas otherwise, counted in the process's memory until the next picture reuses it.
var release = func() { C.malloc_trim(0) }

func process(data []byte, o Options) (Processed, error) {
	// libvips reads the buffer while the images live: in C memory, not Go's
	buf := C.CBytes(data)
	defer C.free(buf)
	size := C.size_t(len(data))

	if err := checkHeader(buf, size, o); err != nil {
		return Processed{}, err
	}
	var shrunk *C.VipsImage
	if C.pic_thumbnail(buf, size, C.int(o.Edge), &shrunk) != 0 {
		return Processed{}, unreadable()
	}
	defer C.g_object_unref(C.gpointer(shrunk))
	lazy := shrunk
	if o.Output == OutputJPEG {
		var rgb *C.VipsImage
		if C.pic_rgb(shrunk, &rgb) != 0 {
			return Processed{}, vipsError()
		}
		defer C.g_object_unref(C.gpointer(rgb))
		lazy = rgb
	}
	// Decoded once here, so a broken file fails as unreadable and the thumbnail is made from the stored picture
	img := C.vips_image_copy_memory(lazy)
	if img == nil {
		return Processed{}, unreadable()
	}
	defer C.g_object_unref(C.gpointer(img))

	content, err := encode(img, o.Output, o.Quality)
	if err != nil {
		return Processed{}, err
	}
	var small *C.VipsImage
	if C.pic_shrink(img, C.int(o.ThumbEdge), &small) != 0 {
		return Processed{}, vipsError()
	}
	defer C.g_object_unref(C.gpointer(small))
	thumb, err := encode(small, o.Output, o.ThumbQuality)
	if err != nil {
		return Processed{}, err
	}
	return Processed{Content: content, Thumb: thumb, Width: int(img.Xsize), Height: int(img.Ysize)}, nil
}

// checkHeader refuses, from the header alone, a format not asked for and a picture of too many pixels.
func checkHeader(buf unsafe.Pointer, size C.size_t, o Options) error {
	header := C.pic_header(buf, size)
	if header == nil {
		return unreadable()
	}
	defer C.g_object_unref(C.gpointer(header))
	format, known := loaders[C.GoString(C.pic_loader(header))]
	if !known || !slices.Contains(o.Formats, format) {
		return ErrUnreadable
	}
	// libheif also opens AVIF, which is not among the formats
	if format == HEIC && C.GoString(C.pic_heif_compression(header)) != "hevc" {
		return ErrUnreadable
	}
	if int64(header.Xsize)*int64(header.Ysize) > o.MaxPixels {
		return ErrUnreadable
	}
	return nil
}

func encode(img *C.VipsImage, output Output, quality int) ([]byte, error) {
	var out unsafe.Pointer
	var length C.size_t
	var failed C.int
	if output == OutputJPEG {
		failed = C.pic_jpeg(img, C.int(quality), &out, &length)
	} else {
		failed = C.pic_webp(img, C.int(quality), &out, &length)
	}
	if failed != 0 {
		return nil, vipsError()
	}
	defer C.g_free(C.gpointer(out))
	return C.GoBytes(out, C.int(length)), nil
}

// unreadable is ErrUnreadable after a libvips call failed on the picture; libvips' own message is dropped.
func unreadable() error {
	C.vips_error_clear()
	return ErrUnreadable
}

// vipsError takes libvips' error message off its buffer (where it would pile up) as an error.
func vipsError() error {
	msg := C.GoString(C.vips_error_buffer())
	C.vips_error_clear()
	return errors.New("libvips: " + msg)
}
