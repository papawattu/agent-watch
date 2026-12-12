Bug: thumbnails of phone photos come out rotated 90°

Owner report on prod: thumbnails of the picker-imported photos are rotated 90°. Phone cameras store the
image in the sensor's native orientation and add an EXIF Orientation tag saying how to display it; the
thumbnails ignore that tag.

Make `GenerateThumbnail(srcPath, dstPath, maxDim)` in `internal/scanner` produce a thumbnail that
displays upright according to the source's EXIF Orientation (standard values 1..8; e.g. 6 = rotate 90°
clockwise, 8 = rotate 90° counter-clockwise, 3 = rotate 180°). The longest side of the result is still
`maxDim`: an 800x400 JPEG tagged orientation 6 or 8 gives a 200x400 thumbnail, tagged 3 or 1 gives
400x200. Images with no EXIF, or orientation 1, are unchanged, and undecodable input is still an error.
Add a test.
