const { spawnSync } = require("node:child_process");
const fs = require("node:fs");
const path = require("node:path");

const root = path.resolve(__dirname, "..", "..");
const outDir = path.resolve(__dirname, "..", "bin");
const targets = [
  ["darwin", "arm64", "walsy-system1-darwin-arm64"],
  ["darwin", "amd64", "walsy-system1-darwin-amd64"],
  ["linux", "amd64", "walsy-system1-linux-amd64"],
  ["linux", "arm64", "walsy-system1-linux-arm64"],
  ["windows", "amd64", "walsy-system1-windows-amd64.exe"],
  ["windows", "arm64", "walsy-system1-windows-arm64.exe"],
];

fs.mkdirSync(outDir, { recursive: true });

for (const [goos, goarch, name] of targets) {
  const result = spawnSync(
    "go",
    ["build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", path.join(outDir, name), "./cmd/walsy-system1"],
    { cwd: root, stdio: "inherit", env: { ...process.env, CGO_ENABLED: "0", GOOS: goos, GOARCH: goarch } },
  );
  if (result.status !== 0) {
    process.exit(result.status ?? 1);
  }
}
