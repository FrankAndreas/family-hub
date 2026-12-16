package pictures

/*
#cgo pkg-config: vips
#include <vips/vips.h>

// Defined in pictures.go.
int pic_rgb(VipsImage *in, VipsImage **out);

// The file is read through a source: vips_thumbnail on a file name takes no loader options (fail_on) except inside the
// name, where a path with brackets would break them.
static VipsImage *pic_source_header(VipsSource *source) {
	return vips_image_new_from_source(source, "", NULL);
}

// Upright by the orientation, inside width × height, never larger. A JPEG is decoded at a fraction of its size
// (the NAS's CPU is small). Only a truncated file fails, as in pic_thumbnail.
static int pic_fit(VipsSource *source, int width, int height, VipsImage **out) {
	return vips_thumbnail_source(source, out, width, "height", height, "size", VIPS_SIZE_DOWN,
		"option_string", "fail_on=truncated", NULL);
}

// Without metadata (location, camera) but the colour profile: iPhone photos are Display P3, and without it they look
// pale. The profile is no private data.
static int pic_jpeg_icc(VipsImage *in, int quality, void **buf, size_t *len) {
	return vips_jpegsave_buffer(in, buf, len, "Q", quality, "keep", VIPS_FOREIGN_KEEP_ICC, NULL);
}
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"unsafe"
)

// FitOptions are the choices of Fit; none has a default.
type FitOptions struct {
	// Formats are what the file may be; anything else is ErrUnreadable.
	Formats []Format
	// MaxPixels is the largest picture opened (width × height), against small files that unpack into giant pictures.
	MaxPixels int64
	// Width and Height are the box the picture is shrunk into, keeping its proportions; smaller ones keep their size.
	Width, Height int
	// Quality is the JPEG encoder's, 1 to 100.
	Quality int
}

// check finds a mistake in the options: the app's, so never ErrUnreadable.
func (o FitOptions) check() error {
	if len(o.Formats) == 0 {
		return errors.New("pictures: no formats")
	}
	for _, f := range o.Formats {
		if !slices.Contains([]Format{JPEG, PNG, WebP, GIF, HEIC}, f) {
			return fmt.Errorf("pictures: unknown format %q", f)
		}
	}
	if o.MaxPixels < 1 || o.Width < 1 || o.Height < 1 {
		return fmt.Errorf("pictures: MaxPixels %d, Width %d and Height %d must be at least 1", o.MaxPixels, o.Width, o.Height)
	}
	if o.Quality < 1 || o.Quality > 100 {
		return fmt.Errorf("pictures: Quality %d must be 1 to 100", o.Quality)
	}
	return nil
}

// Fit reads the picture at path and returns it as a JPEG: upright, inside the box, without metadata but with its
// colour profile. Transparency becomes white. A missing file is the error of os.Stat (fs.ErrNotExist); not a picture
// of o.Formats, a truncated one, or one of more than o.MaxPixels: ErrUnreadable. Options that can't work are another
// error.
//
// Like Process, one picture at a time: the others wait their turn, or leave with ctx's error when it is cancelled.
func Fit(ctx context.Context, path string, o FitOptions) ([]byte, error) {
	if err := o.check(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	return inSlot(ctx, func() ([]byte, error) { return fit(path, o) })
}

func fit(path string, o FitOptions) ([]byte, error) {
	cpath := C.CString(path)
	source := C.vips_source_new_from_file(cpath)
	C.free(unsafe.Pointer(cpath))
	if source == nil {
		return nil, unreadable()
	}
	defer C.g_object_unref(C.gpointer(source))

	header := C.pic_source_header(source)
	if header == nil {
		return nil, unreadable()
	}
	err := checkHeader(header, o.Formats, o.MaxPixels)
	C.g_object_unref(C.gpointer(header))
	if err != nil {
		return nil, err
	}
	var shrunk *C.VipsImage
	if C.pic_fit(source, C.int(o.Width), C.int(o.Height), &shrunk) != 0 {
		return nil, unreadable()
	}
	defer C.g_object_unref(C.gpointer(shrunk))
	var rgb *C.VipsImage
	if C.pic_rgb(shrunk, &rgb) != 0 {
		return nil, vipsError()
	}
	defer C.g_object_unref(C.gpointer(rgb))
	// Decoded once here, so a broken file fails as unreadable, not while it is encoded
	img := C.vips_image_copy_memory(rgb)
	if img == nil {
		return nil, unreadable()
	}
	defer C.g_object_unref(C.gpointer(img))

	var out unsafe.Pointer
	var length C.size_t
	if C.pic_jpeg_icc(img, C.int(o.Quality), &out, &length) != 0 {
		return nil, vipsError()
	}
	defer C.g_free(C.gpointer(out))
	return C.GoBytes(out, C.int(length)), nil
}
