### Added

- Add `updater.ErrGone`, which `Download` fails with once every source answers 404 or 410 for the package.

### Fixed

- Check again and offer the newer release when the one being downloaded is gone from every source.
