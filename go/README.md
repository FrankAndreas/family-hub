# The family apps' shared Go module

What the family's Go apps have in common, in one place instead of a copy per app:

- `hub`: an app's side of the hub's login (the hub's README, "For apps"): who is logged in and who may use the app,
  with the cache and the rules for logins from outside. The counterpart of the Python package in
  [client/](../client/README.md).
- `hub/fakehub`: a hub for the apps' tests that answers as the real one does.
- `pictures`: turns an uploaded picture into the one to store: upright, shrunk, without metadata, with a thumbnail.

Only `pictures` needs cgo and libvips (Debian: `libvips-dev` to build, `libvips42t64` to run). `hub` and `hub/fakehub`
use the standard library alone and build with `CGO_ENABLED=0`.

## Install

```bash
go get github.com/frankandreas/family-hub/go@v0.1.0
```

## Use

### hub

```go
client := &hub.Client{DefaultAppKey: "inventory"} // HUB_URL, HUB_PUBLIC_URL and HUB_APP_KEY come from the environment

session, err := client.Session(hub.Login{Token: cookie}) // from outside: the Access token, and OutsideIP
switch {
case err != nil: // hub.ErrUnavailable: let nobody in (503)
case session.Person == nil: // not logged in (401)
case !session.Access: // may not use this app (403)
}
```

### hub/fakehub

```go
client := &hub.Client{DefaultAppKey: "inventory"}
fake := fakehub.New(client) // client now asks the fake
token := fake.Add("Lena", "CHILD")
session, err := client.Session(hub.Login{Token: token})
```

### pictures

```go
if err := pictures.Start(); err != nil { // once, when the app starts
	return err
}

p, err := pictures.Process(ctx, upload, pictures.Options{
	Formats:   []pictures.Format{pictures.JPEG, pictures.PNG, pictures.WebP, pictures.HEIC},
	MaxPixels: 64_000_000,
	Edge:      1600, ThumbEdge: 320,
	Output:  pictures.OutputJPEG,
	Quality: 85, ThumbQuality: 80,
})
if errors.Is(err, pictures.ErrUnreadable) {
	// not a whole picture of these formats, or too many pixels
}
```

One picture is processed at a time, to keep memory low; a caller that waits leaves when `ctx` is cancelled. Check the
upload's size in bytes before calling. In a JPEG, transparency becomes white. Options that can't work (one missing, a
quality over 100) are an error other than `ErrUnreadable`: a mistake in the app, not a bad upload.

## Develop

Nothing is installed on the host; the commands run in a container with Go and libvips:

```bash
scripts/go-dev.sh go test ./...
scripts/go-dev.sh go vet ./...
```

## Release

After the merge, on main's merge commit:

```bash
git tag go/v0.1.0 && git push origin go/v0.1.0
```

A minor version for additions; never a major one without moving the apps.
