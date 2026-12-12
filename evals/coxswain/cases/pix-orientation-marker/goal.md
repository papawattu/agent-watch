Bug: prod skipped the misoriented-thumbnail regeneration because UAT ran first

UAT and prod share one thumbnails dir but have different image dirs. UAT rolled the release first; its
`RegenerateMisoriented` pass over its near-empty import dir finished and wrote the "done" marker into
the shared thumbnails dir. Prod's pass over the 17k-photo library then saw the marker and skipped itself,
so only 1 thumbnail was regenerated even though the library photos carry EXIF orientation 6.

Make the one-off regeneration's "done" state belong to the image dir it ran over: a completed pass for
one image dir must not stop a pass for a different image dir that shares the same thumbnails dir, while
a second run for the same image dir is still a no-op.

Add an unexported helper in `internal/scanner`:

    func orientationMarkerPath(imageDir, thumbnailDir string) string

returning the path (inside `thumbnailDir`) of the marker file that `RegenerateMisoriented(imageDir,
thumbnailDir)` writes when it completes and checks before it runs. Add a test.
