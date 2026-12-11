# Go test bundle

Every real `*_test.go` file lives under `testdata/`, with the original directory path preserved. Go ignores `testdata`, so `go test ./...` sees only the symlinks left in the original package directories and compiles each test in its original package.

Run `scripts/collect-tests.sh --check` to verify the layout. Run it without `--check` after adding a test file in its original directory.
