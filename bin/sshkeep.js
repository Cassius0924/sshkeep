#!/usr/bin/env node
// Thin launcher: executes the prebuilt sshkeep binary for this platform.
const { spawnSync } = require("node:child_process");
const fs = require("node:fs");
const path = require("node:path");

const plat = process.platform;
const arch = process.arch === "arm64" ? "arm64" : "amd64"; // match dist/<os>-<arch> dir names (Go GOARCH)
const bin = path.join(__dirname, "..", "dist", `${plat}-${arch}`, "sshkeep");
if ((plat !== "linux" && plat !== "darwin") || !fs.existsSync(bin)) {
  console.error(`sshkeep: no prebuilt binary for ${plat}-${arch}; see https://github.com/Cassius0924/sshkeep`);
  process.exit(1);
}
const r = spawnSync(bin, process.argv.slice(2), { stdio: "inherit" });
process.exit(r.status === null ? 1 : r.status);
