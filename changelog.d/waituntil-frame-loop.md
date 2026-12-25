### Fixed

- Pace `nsgotest` waits to real time while only frames the app asked for remain, so a frame loop no longer starves the goroutines it waits for. (#0)
